package app

import (
	"slices"
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// A link outside the pages opens its page and closes Now playing.
func TestPageLinkOpensPage(t *testing.T) {
	a := newTestApp(t)
	a.nowPlaying.open.Set(true)
	tt := a.tester(t, func() {
		a.pageLink(func() string { return "Composers" }, func() string { return "/composers" }, textSecondary)
	}, 300, 100, ui.TesterOptions{})
	if err := tt.Click("Composers"); err != nil {
		t.Fatal(err)
	}
	if r := a.nav.Peek(); r.Path() != "/composers" || !r.CanGoBack() || a.nowPlaying.open.Peek() {
		t.Errorf("after the link the pages show %s, Now playing open %v", r.Path(), a.nowPlaying.open.Peek())
	}
}

// rowsApp mounts a list of rows a to e, which the keys move through from
// the start row c, beside a button. Return records the row it acts on and
// Delete removes it.
func rowsApp(t *testing.T) (tt *ui.Tester, keys *ui.Signal[[]string], entered *[]string) {
	t.Helper()
	keys = ui.NewSignalFunc([]string{"a", "b", "c", "d", "e"}, slices.Equal)
	entered = &[]string{}
	a := newTestApp(t)
	tt = a.tester(t, func() {
		secondaryButton(nil, "Before")
		list := ui.Column().Label("Rows")
		k := newRowKeys(list, rowList[string]{
			keys:   keys.Get,
			start:  func() int { return 2 },
			reveal: func(int) {},
			enter:  func(i int) { *entered = append(*entered, keys.Peek()[i]) },
			remove: func(i int) { keys.Set(slices.Delete(slices.Clone(keys.Peek()), i, i+1)) },
		})
		list.Children(func() {
			ui.For(keys.Get, func(key string) string { return key }, func(key string) {
				on := k.selected(key)
				ui.Text("Row "+key).Style(s.Height(28), s.When(on, plate)).AccessSelected(on)
			})
		})
	}, 300, 300, ui.TesterOptions{})
	return tt, keys, entered
}

// selectedRow returns the row that shows the selection, "" for none.
func selectedRow(tt *ui.Tester) string {
	for _, n := range tt.AccessAll() {
		if n.Selected {
			return n.Name
		}
	}
	return ""
}

// The keys select rows from the start row while the list has the focus,
// and the selection shows only while a key moved it or the focus came
// from the keyboard, never from the pointer alone.
func TestRowKeysSelect(t *testing.T) {
	tt, keys, entered := rowsApp(t)

	if err := tt.Click("Row a"); err != nil {
		t.Fatal(err)
	}
	if got := selectedRow(tt); got != "" {
		t.Errorf("a click selects %q", got)
	}
	tt.Key(0, ui.KeyDown)
	if got := selectedRow(tt); got != "Row c" {
		t.Errorf("Down after a click selects %q, want the start row", got)
	}
	for _, step := range []struct {
		key  ui.Key
		want string
	}{{ui.KeyDown, "Row d"}, {ui.KeyUp, "Row c"}, {ui.KeyHome, "Row a"}, {ui.KeyUp, "Row a"}, {ui.KeyEnd, "Row e"}, {ui.KeyDown, "Row e"}} {
		tt.Key(0, step.key)
		if got := selectedRow(tt); got != step.want {
			t.Errorf("after %v the selection is on %q, want %q", step.key, got, step.want)
		}
	}
	tt.Key(0, ui.KeyEnter)
	if !slices.Equal(*entered, []string{"e"}) {
		t.Errorf("Return acted on %v", *entered)
	}
	// The last row gone, the one before takes the selection.
	tt.Key(0, ui.KeyDelete)
	if got := selectedRow(tt); !slices.Equal(keys.Peek(), []string{"a", "b", "c", "d"}) || got != "Row d" {
		t.Errorf("after Delete the rows are %v, the selection on %q", keys.Peek(), got)
	}

	tt.Key(ui.Shift, ui.KeyTab)
	if got := selectedRow(tt); got != "" || !tt.Focused("Before") {
		t.Errorf("with the focus gone the selection shows on %q", got)
	}
	tt.Key(0, ui.KeyTab)
	if got := selectedRow(tt); got != "Row c" {
		t.Errorf("Tab into the list selects %q, want the start row", got)
	}
}
