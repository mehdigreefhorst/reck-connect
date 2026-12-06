package orchestrator

// The system prompt an orchestrator launches with is the baseline, its
// extra instructions and the shared role prompt together, and Claude
// refuses to start one over agent.MaxPreambleBytes. Saving either part
// is refused when the sum would not fit, so the user learns it in the
// settings rather than from an orchestrator that will not start.

import (
	"fmt"

	"github.com/rudie-verweij/reck-connect/daemon/internal/agent"
)

// preambleOverflow is how many bytes too long orchestrator name's system
// prompt would be with extra instructions and role prompt; 0 when it fits.
func (c *Controller) preambleOverflow(id, name, extra, rolePrompt string) (int, error) {
	got, err := c.cfg.Manager.ComposedPreambleWith(ProjectID, ownPreamble(id, name, extra), rolePrompt)
	if err != nil {
		return 0, err
	}
	return max(0, len(got)-agent.MaxPreambleBytes), nil
}

// checkExtraInstructions refuses extra instructions for orchestrator id
// that do not fit beside the current role prompt.
func (c *Controller) checkExtraInstructions(id, extra string) error {
	name := id
	if e, ok := c.entryOf(id); ok {
		name = e.Name
	}
	over, err := c.preambleOverflow(id, name, extra, c.Settings().EffectivePrompt())
	if err != nil {
		return err
	}
	if over > 0 {
		return fmt.Errorf("%w: the extra instructions are too long: with the shared role prompt they are %d bytes over the %d-byte limit of a system prompt; shorten them (or the role prompt)",
			ErrInvalidPermissions, over, agent.MaxPreambleBytes)
	}
	return nil
}

// checkRolePrompt refuses a role prompt that leaves no room for some
// orchestrator's extra instructions.
func (c *Controller) checkRolePrompt(rolePrompt string) error {
	for _, info := range c.List() {
		over, err := c.preambleOverflow(info.ID, info.Name, c.permsFor(info.ID).ExtraInstructions, rolePrompt)
		if err != nil {
			return err
		}
		if over > 0 {
			return fmt.Errorf("the role prompt is too long: with the extra instructions of %q it is %d bytes over the %d-byte limit of a system prompt; shorten one of them",
				info.Name, over, agent.MaxPreambleBytes)
		}
	}
	return nil
}
