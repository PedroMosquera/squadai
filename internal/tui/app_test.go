package tui

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
)

var ansiCodes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func plain(s string) string { return ansiCodes.ReplaceAllString(s, "") }

// app runs the model like a real program does, with commands in the background
// and the apply asking for its review inside the same screen.
type app struct {
	t       *testing.T
	m       Model
	msgs    chan tea.Msg
	home    string
	project string
}

// newApp starts the TUI in an empty project called demo-app with its own home,
// on a machine that has OpenCode, Claude Code and Codex.
func newApp(t *testing.T) *app {
	t.Helper()
	home, project := t.TempDir(), filepath.Join(t.TempDir(), "demo-app")
	for _, dir := range []string{project, filepath.Join(home, ".config/opencode"), filepath.Join(home, ".claude"), filepath.Join(home, ".codex")} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	t.Setenv("HOME", home)
	t.Chdir(project)
	a := &app{t: t, msgs: make(chan tea.Msg, 10000), home: home, project: project}
	quit := make(chan struct{})
	hook, tty := cli.ReviewPromptHook, cli.IsTTYHook
	cli.ReviewPromptHook = reviewInside(func(msg tea.Msg) { a.msgs <- msg }, quit)
	cli.IsTTYHook = func() bool { return true }
	t.Cleanup(func() {
		close(quit)
		cli.ReviewPromptHook, cli.IsTTYHook = hook, tty
	})
	a.m = NewModel("1.2.3", nil, home)
	a.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	return a
}

// newSetUpApp is newApp in a project whose setup is saved but not applied.
func newSetUpApp(t *testing.T, args ...string) *app {
	t.Helper()
	a := newApp(t)
	if len(args) == 0 {
		args = []string{"--preset=solo-power", "--agents=opencode,claude-code,codex", "--mcp=context7"}
	}
	if err := cli.RunInit(args, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	a.openMenu()
	return a
}

// newAppliedApp is newSetUpApp after its first apply.
func newAppliedApp(t *testing.T, args ...string) *app {
	t.Helper()
	a := newSetUpApp(t, args...)
	a.applyAll()
	a.openMenu()
	return a
}

func (a *app) do(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	go func() {
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				a.do(c)
			}
		case nil:
		default:
			a.msgs <- msg
		}
	}()
}

func (a *app) send(msg tea.Msg) {
	next, cmd := a.m.Update(msg)
	a.m = next.(Model)
	a.do(cmd)
}

// press sends keys: a name bubbletea uses, or a single character.
func (a *app) press(keys ...string) {
	for _, k := range keys {
		a.send(keyMsg(k))
	}
}

// teaSize is a window size message, as width and height.
func teaSize(size [2]int) tea.WindowSizeMsg {
	return tea.WindowSizeMsg{Width: size[0], Height: size[1]}
}

func (a *app) typeText(s string) {
	for _, r := range s {
		a.press(string(r))
	}
}

func keyMsg(k string) tea.KeyMsg {
	names := map[string]tea.KeyType{
		"enter": tea.KeyEnter, "esc": tea.KeyEsc, "up": tea.KeyUp, "down": tea.KeyDown, "left": tea.KeyLeft,
		"right": tea.KeyRight, "tab": tea.KeyTab, "shift+tab": tea.KeyShiftTab, "ctrl+c": tea.KeyCtrlC,
		"ctrl+u": tea.KeyCtrlU, "backspace": tea.KeyBackspace, "pgup": tea.KeyPgUp, "pgdown": tea.KeyPgDown,
	}
	if k == " " {
		return tea.KeyMsg{Type: tea.KeySpace, Runes: []rune{' '}}
	}
	if kind, ok := names[k]; ok {
		return tea.KeyMsg{Type: kind}
	}
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(k)}
}

// wait handles messages until the program is in the state named what.
func (a *app) wait(what string, done func(Model) bool) {
	a.t.Helper()
	timeout := time.After(30 * time.Second)
	for !done(a.m) {
		select {
		case msg := <-a.msgs:
			a.send(msg)
		case <-timeout:
			a.t.Fatalf("still waiting for %s, on:\n%s", what, a.view())
		}
	}
}

func on(s screen) func(Model) bool { return func(m Model) bool { return m.screen == s } }

func (a *app) view() string { return plain(a.m.View()) }

func (a *app) openMenu() {
	a.t.Helper()
	next, cmd := a.m.toMenu()
	a.m = next
	a.m.home = homeState{}
	a.do(cmd)
	a.wait("the home screen", func(m Model) bool { return m.home.loaded })
}

func (a *app) applyAll() {
	a.t.Helper()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("y")
	a.wait("the result", on(screenResult))
	if a.m.err != nil {
		a.t.Fatalf("apply: %v\n%s", a.m.err, a.m.output)
	}
}

func (a *app) shows(wants ...string) {
	a.t.Helper()
	for _, want := range wants {
		if !strings.Contains(a.view(), want) {
			a.t.Errorf("missing %q in:\n%s", want, a.view())
		}
	}
}

func (a *app) hides(texts ...string) {
	a.t.Helper()
	for _, text := range texts {
		if strings.Contains(a.view(), text) {
			a.t.Errorf("must not show %q in:\n%s", text, a.view())
		}
	}
}

// files lists every file and folder under the project and home with its content.
func (a *app) files() map[string]string {
	a.t.Helper()
	out := make(map[string]string)
	for _, root := range []string{a.project, a.home} {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			data, err := os.ReadFile(path)
			out[path] = string(data)
			return err
		})
		if err != nil {
			a.t.Fatal(err)
		}
	}
	return out
}

func (a *app) sameFiles(before map[string]string) {
	a.t.Helper()
	after := a.files()
	for _, path := range slices.Compact(slices.Sorted(slices.Values(append(sortedKeys(before), sortedKeys(after)...)))) {
		old, had := before[path]
		now, has := after[path]
		if had != has || old != now {
			a.t.Errorf("%s changed: existed %v, exists %v", path, had, has)
		}
	}
}
