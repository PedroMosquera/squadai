package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/PedroMosquera/squadai/internal/cli"
	"github.com/PedroMosquera/squadai/internal/domain"
)

func TestRemove_C_1_RunsOnlyAfterTheFolderNameIsTyped(t *testing.T) {
	a := newAppliedApp(t)
	before := a.files()

	a.press("7")
	a.shows("Remove SquadAI", "will be deleted", "A backup will be in History", "Type demo-app to confirm")
	if list := plain(strings.Join(a.m.removePage().body, "\n")); !strings.Contains(list, "- .squadai") {
		t.Errorf("the setup folder is deleted too, so the list must show it:\n%s", list)
	}
	a.press("enter", "y", "enter")
	a.press("ctrl+u")
	a.typeText("demo-ap")
	a.hides("enter remove")
	a.press("enter")
	a.typeText("pp")
	a.press("enter")
	if a.m.screen != screenRemoveConfirm {
		t.Fatalf("a wrong word must stay on the screen, got screen %d", a.m.screen)
	}
	a.sameFiles(before)

	a.press("esc")
	if a.m.screen != screenMenu {
		t.Fatalf("esc must go back to the menu, got screen %d", a.m.screen)
	}
	a.press("7", "enter")
	a.sameFiles(before)

	a.typeText("demo-appx")
	a.press("backspace")
	a.shows("enter remove SquadAI")
	a.press("enter")
	a.wait("the removal", on(screenResult))
	if a.m.err != nil {
		t.Fatal(a.m.err)
	}
	if _, err := os.Stat(filepath.Join(a.project, ".squadai")); !os.IsNotExist(err) {
		t.Errorf("the typed name must remove the setup (stat: %v)", err)
	}
}

func TestRemoveWord_IsTypeable(t *testing.T) {
	for folder, want := range map[string]string{
		"demo-app": "demo-app", "my app (2)": "my app (2)", "proyecto-ñ": "remove", "日本": "remove",
	} {
		dir := filepath.Join(t.TempDir(), folder)
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		t.Chdir(dir)
		if got := removeWord(); got != want {
			t.Errorf("in %q the word is %q, want %q", folder, got, want)
		}
	}
}

func TestRestore_C_2_RunsOnlyAfterYOnAScreenThatListsItsEffect(t *testing.T) {
	a := newAppliedApp(t)
	before := a.files()

	a.press("5")
	a.wait("the backups", func(m Model) bool { return m.history != nil })
	a.press("y")
	a.sameFiles(before)
	a.press("enter")
	a.shows("Restore a backup", "no backup of them is made first", "Deleted, because the backup was made before they existed", "AGENTS.md")
	for _, key := range []string{"enter", "r", "n"} {
		a.press(key)
	}
	if a.m.screen != screenHistory {
		t.Fatalf("n must go back to the backups, got screen %d", a.m.screen)
	}
	a.sameFiles(before)

	a.press("enter", "y")
	a.wait("the restore", on(screenResult))
	if a.m.err != nil {
		t.Fatal(a.m.err)
	}
	if _, err := os.Stat(filepath.Join(a.project, "AGENTS.md")); !os.IsNotExist(err) {
		t.Errorf("restoring the first backup must delete AGENTS.md (stat: %v)", err)
	}
}

func TestReview_C_3_LeavingItWithoutYesWritesNothing(t *testing.T) {
	leave := map[string][]string{
		"esc": {"esc"}, "n": {"n"}, "q": {"q"},
		"n inside the files":  {"enter", "n"},
		"q inside a diff":     {"enter", "enter", "q"},
		"three times esc":     {"enter", "enter", "esc", "esc", "esc"},
		"y closes only help":  {"?", "y", "esc"},
		"enter opens, no yes": {"enter", "enter", "enter", "n"},
	}
	for name, keys := range leave {
		t.Run(name, func(t *testing.T) {
			a := newSetUpApp(t)
			before := a.files()
			a.press("1")
			a.wait("the review", on(screenReview))
			a.shows("Nothing is written until you press y.")
			a.press(keys...)
			a.wait("the canceled screen", on(screenApplyCanceled))
			a.shows("Nothing was applied", "have not changed")
			a.hides("all set", "✓")
			a.sameFiles(before)
		})
	}
}

func TestReview_C_3_QuittingWritesNothing(t *testing.T) {
	a := newSetUpApp(t)
	before := a.files()
	a.press("1")
	a.wait("the review", on(screenReview))
	a.press("ctrl+c")
	if !a.m.quitting {
		t.Fatal("ctrl+c must quit")
	}
	a.sameFiles(before)
}

func TestReviewInside_C_3_AnswersNoWhenTheProgramEnds(t *testing.T) {
	quit := make(chan struct{})
	close(quit)
	asked := false
	decision, err := reviewInside(func(tea.Msg) { asked = true }, quit)([]domain.PreviewEntry{{}}, []cli.AdapterSelection{})
	if err != nil || !asked || decision.Confirmed {
		t.Errorf("want no, got %+v asked %v err %v", decision, asked, err)
	}
}

func TestCanceledReview_CanBeOpenedAgainAndFinishesTheSetup(t *testing.T) {
	a := newApp(t)
	a.m = a.m.startQuickSetup(false)
	a.press(" ", "enter", "enter", "enter", "enter")
	a.wait("the review", on(screenReview))
	a.press("n")
	a.wait("the canceled screen", on(screenApplyCanceled))
	a.shows("Your choices are saved in .squadai/project.json.")
	a.press("enter")
	a.wait("the second review", on(screenReview))
	a.press("y")
	a.wait("the end of the setup", on(screenQuickDone))
	a.shows("You're all set")
	if _, err := os.Stat(filepath.Join(a.project, "AGENTS.md")); err != nil {
		t.Error(err)
	}
	a.press("enter")
	a.wait("the home screen", func(m Model) bool { return m.screen == screenMenu && m.home.loaded })
	if a.m.setupFlow {
		t.Error("the setup is over, so the next apply must not end like a setup")
	}
}

func TestSkillInstall_EnterDoesNotRunIt(t *testing.T) {
	a := newApp(t)
	bin := t.TempDir()
	ran := filepath.Join(bin, "ran")
	if err := os.WriteFile(filepath.Join(bin, "npx"), []byte("#!/bin/sh\necho \"$@\" > "+ran+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":/bin:/usr/bin")
	a.press("esc", "4", "enter")
	a.shows("Install a skill", "npx skills add", "written by its community author")
	a.press("enter", " ")
	if a.m.screen != screenSkillInstallConfirm {
		t.Fatalf("enter opened this screen, so it must not confirm it, got screen %d", a.m.screen)
	}
	if _, err := os.Stat(ran); err == nil {
		t.Fatal("the install ran without y")
	}
	a.press("y")
	a.wait("the install", on(screenResult))
	if data, err := os.ReadFile(ran); err != nil || !strings.HasPrefix(string(data), "skills add") {
		t.Errorf("y must run the install, got %q %v", data, err)
	}
}
