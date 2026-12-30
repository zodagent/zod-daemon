package main

import (
	"context"
	"errors"
	"strings"
)

// computer_controls: what a window offers, as a person would read it (the names of its buttons, fields and links). A decision model cannot look at a picture, so a desktop
// automation (computer_act) chooses among these names, exactly as a browser automation chooses among the labels of a page's controls.

type ctrlInfo struct{ Role, Name string }

type controlLister interface {
	controls(ctx context.Context, win winInfo) ([]ctrlInfo, error)
}

func init() {
	localTools = append(localTools,
		tool{Name: "computer_controls", Group: "computer", Spec: "window:s?", Desc: "The controls of a window (the focused one by default, or by part of its title): the role and accessible name of each visible button, field, link and menu item, in reading order. Click one with computer_click {name}. (Where the desktop has no accessibility bus, you are told.)", Local: computerControls},
	)
}

func pickWindow(ctx context.Context, d desktop, q string) (*winInfo, error) {
	ws, err := windowsOf(d, ctx)
	if err != nil {
		return nil, err
	}
	if q == "" {
		if w := focusedOf(ws); w != nil {
			return w, nil
		}
		return nil, errors.New("no window has the focus: name one with window, or bring one to the front with computer_focus")
	}
	for i := range ws {
		if matchWindow(ws[i], q) {
			return &ws[i], nil
		}
	}
	return nil, errors.New("no window matches " + q)
}

func computerControls(_ *Daemon, ctx context.Context, a map[string]any) (any, error) {
	return withDesk(ctx, func(d desktop) (any, error) {
		win, err := pickWindow(ctx, d, strings.TrimSpace(argStr(a, "window")))
		if err != nil {
			return nil, err
		}
		cl, ok := d.(controlLister)
		if !ok {
			return nil, errors.New("this computer cannot list a window's controls (no accessibility bus): use computer_screenshot and click by position")
		}
		list, err := cl.controls(ctx, *win)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, len(list))
		for _, c := range list {
			out = append(out, map[string]any{"role": c.Role, "name": c.Name})
		}
		return map[string]any{"window": win.Title, "app": win.App, "controls": out}, nil
	})
}
