package ui

import (
	"strconv"

	tea "charm.land/bubbletea/v2"
)

// Vim-style key handling: count prefixes ("5j", "20G"), two-key commands
// ("gg", "gt", "zz") and a per-tab jump list (ctrl+o / ctrl+i).

// vimPrefix consumes count digits and the first key of two-key commands.
// It reports whether the key was consumed. When it completes a two-key
// command it returns the full sequence in seq.
func (a *App) vimPrefix(k string) (consumed bool, seq string) {
	if a.pending != "" {
		seq = a.pending + k
		a.pending = ""
		return false, seq
	}
	if len(k) == 1 && k[0] >= '0' && k[0] <= '9' && (k != "0" || a.count > 0) {
		if a.count < 1_000_000 {
			a.count = a.count*10 + int(k[0]-'0')
		}
		return true, ""
	}
	if k == "g" || k == "z" {
		a.pending = k
		return true, ""
	}
	return false, ""
}

// takeCount returns the pending count (or def when none) and resets it.
func (a *App) takeCount(def int) int {
	n := a.count
	a.count = 0
	if n == 0 {
		return def
	}
	return n
}

// showCmd is the partially typed command (count and pending key), shown in
// the status bar like vim's 'showcmd'.
func (a *App) showCmd() string {
	s := ""
	if a.count > 0 {
		s = strconv.Itoa(a.count)
	}
	return s + a.pending
}

// ---------------------------------------------------------------------------
// jump list

const maxJumps = 100

// jump is a remembered position: the tab's view stack and the cursor in its
// top view.
type jump struct {
	stack    []view
	row, col int
}

func position(v view) (row, col int) {
	switch v := v.(type) {
	case *tableView:
		return v.grid.cursor, v.grid.col
	case *recordView:
		return v.cursor, 0
	}
	return 0, 0
}

func (a *App) snapshot() jump {
	t := a.cur()
	row, col := position(t.top())
	return jump{stack: append([]view(nil), t.stack...), row: row, col: col}
}

func samePlace(x, y jump) bool {
	return x.stack[len(x.stack)-1] == y.stack[len(y.stack)-1] && x.row == y.row && x.col == y.col
}

// recordJump remembers the current position before a jump. Like Neovim's
// jumpoptions=stack, jumping from the middle of the list drops the entries
// after it.
func (a *App) recordJump() {
	t := a.cur()
	t.jumps = t.jumps[:t.jumpIdx]
	j := a.snapshot()
	if n := len(t.jumps); n > 0 && samePlace(t.jumps[n-1], j) {
		t.jumps[n-1] = j
	} else {
		t.jumps = append(t.jumps, j)
	}
	if len(t.jumps) > maxJumps {
		t.jumps = t.jumps[len(t.jumps)-maxJumps:]
	}
	t.jumpIdx = len(t.jumps)
}

// jumpBack (ctrl+o) moves to the previous position in the jump list.
func (a *App) jumpBack(count int) tea.Cmd {
	t := a.cur()
	if t.jumpIdx == 0 {
		return a.setFlash("at the oldest jump", false)
	}
	if t.jumpIdx == len(t.jumps) {
		// Remember where we are so ctrl+i can come back.
		t.jumps = append(t.jumps, a.snapshot())
	}
	here := t.jumps[t.jumpIdx]
	idx := t.jumpIdx
	for count > 0 && idx > 0 {
		idx--
		if !samePlace(t.jumps[idx], here) {
			count--
		}
	}
	if samePlace(t.jumps[idx], here) {
		return a.setFlash("at the oldest jump", false)
	}
	t.jumpIdx = idx
	return a.restoreJump(t.jumps[idx])
}

// jumpForward (ctrl+i / tab) moves to the next position in the jump list.
func (a *App) jumpForward(count int) tea.Cmd {
	t := a.cur()
	if t.jumpIdx >= len(t.jumps)-1 {
		return a.setFlash("at the newest jump", false)
	}
	t.jumpIdx = min(t.jumpIdx+count, len(t.jumps)-1)
	cmd := a.restoreJump(t.jumps[t.jumpIdx])
	if t.jumpIdx == len(t.jumps)-1 {
		// Back at the live position it was saved from.
		t.jumps = t.jumps[:t.jumpIdx]
	}
	return cmd
}

func (a *App) restoreJump(j jump) tea.Cmd {
	t := a.cur()
	t.stack = append([]view(nil), j.stack...)
	_, h := a.bodySize()
	switch v := t.top().(type) {
	case *tableView:
		v.grid.cursor = clamp(j.row, 0, max(0, len(v.grid.rows)-1))
		v.grid.col = clamp(j.col, 0, max(0, len(v.grid.cols)-1))
		v.grid.scrollRows(h)
		if v.discarded {
			// It was left with esc, which may have cancelled its queries.
			v.discarded = false
			if !v.loaded || v.loading || v.loadingMore {
				v.loadingMore = false
				return a.reload(v)
			}
		}
	case *recordView:
		v.cursor = clamp(j.row, 0, max(0, len(v.cols)-1))
	}
	return nil
}
