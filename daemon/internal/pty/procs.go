package pty

import (
	"bufio"
	"bytes"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// childCount returns how many live descendants (children, grandchildren,
// …) pid has. It errors when pid itself is not running, so a caller can
// tell "no children" from "could not tell".
//
// It shells out to ps rather than reading /proc so the same code serves
// a Linux station and a macOS one. It runs once a minute per candidate
// pane, so the cost is irrelevant.
func childCount(pid int) (int, error) {
	out, err := processTable()
	if err != nil {
		return 0, err
	}
	return countDescendants(out, pid)
}

// processTable returns `ps` output listing every process as "pid ppid".
func processTable() ([]byte, error) {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return out, nil
}

// countDescendants parses `ps -o pid=,ppid=` output.
func countDescendants(psOutput []byte, pid int) (int, error) {
	children := make(map[int][]int)
	seen := false
	sc := bufio.NewScanner(bytes.NewReader(psOutput))
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 {
			continue
		}
		p, err1 := strconv.Atoi(fields[0])
		pp, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		if p == pid {
			seen = true
		}
		children[pp] = append(children[pp], p)
	}
	if !seen {
		return 0, fmt.Errorf("pid %d is not running", pid)
	}
	count := 0
	stack := []int{pid}
	visited := map[int]bool{pid: true}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, c := range children[cur] {
			if visited[c] {
				continue
			}
			visited[c] = true
			count++
			stack = append(stack, c)
		}
	}
	return count, nil
}
