package tui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/DogeNet-LLC/omgvela/internal/i18n"
)

// TestTabBar checks that all six labelled tabs fit the 80-column render width
// (79 cells) in the wireframe layout " [1 Overview] 2 Activity  3 Endpoints …",
// whichever tab is active.
func TestTabBar(t *testing.T) {
	const rw = 79
	for _, l := range i18n.Locales {
		tabs := i18n.For(l).Tabs
		for active := range tabs {
			var b strings.Builder
			b.WriteString(" ")
			for i, name := range tabs {
				if i == active {
					fmt.Fprintf(&b, "[%d %s]", i+1, name)
				} else {
					fmt.Fprintf(&b, " %d %s ", i+1, name)
				}
			}
			if w := ansi.StringWidth(strings.TrimRight(b.String(), " ")); w > rw {
				t.Errorf("%s tab bar is %d cells (> %d): %q", l, w, rw, b.String())
			}
		}
	}
}
