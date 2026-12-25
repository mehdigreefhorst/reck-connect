package pty

import (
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

// processTable returns `ps` output listing every process as
// "pid ppid rss args" (rss in KiB, the unit both Linux and macOS ps use;
// args is the full command line).
func processTable() ([]byte, error) {
	out, err := exec.Command("ps", "-axww", "-o", "pid=,ppid=,rss=,args=").Output()
	if err != nil {
		return nil, fmt.Errorf("ps: %w", err)
	}
	return out, nil
}

// countDescendants parses processTable output (the rss and args
// columns are optional).
func countDescendants(psOutput []byte, pid int) (int, error) {
	tree, err := descendants(psOutput, pid)
	if err != nil {
		return 0, err
	}
	return len(tree) - 1, nil
}

// descendantRSS is the resident memory, in bytes, of pid and every
// process below it, from processTable output.
func descendantRSS(psOutput []byte, pid int) (uint64, error) {
	tree, err := descendants(psOutput, pid)
	if err != nil {
		return 0, err
	}
	var kib uint64
	for _, p := range tree {
		kib += p.rssKiB
	}
	return kib << 10, nil
}

type psRow struct {
	pid, ppid int
	rssKiB    uint64
}

// descendants returns pid's own row followed by every descendant's. It
// errors when pid is not in the table.
func descendants(psOutput []byte, pid int) ([]psRow, error) {
	children := make(map[int][]psRow)
	var self *psRow
	sc := newTableScanner(psOutput)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 2 {
			continue
		}
		p, err1 := strconv.Atoi(fields[0])
		pp, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil {
			continue
		}
		row := psRow{pid: p, ppid: pp}
		if len(fields) >= 3 {
			if kib, err := strconv.ParseUint(fields[2], 10, 64); err == nil {
				row.rssKiB = kib
			}
		}
		if p == pid {
			r := row
			self = &r
		}
		children[pp] = append(children[pp], row)
	}
	if self == nil {
		return nil, fmt.Errorf("pid %d is not running", pid)
	}
	out := []psRow{*self}
	stack := []int{pid}
	visited := map[int]bool{pid: true}
	for len(stack) > 0 {
		cur := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, c := range children[cur] {
			if visited[c.pid] {
				continue
			}
			visited[c.pid] = true
			out = append(out, c)
			stack = append(stack, c.pid)
		}
	}
	return out, nil
}
