package pipeline

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/PedroMosquera/squadai/internal/adapters/opencode"
	"github.com/PedroMosquera/squadai/internal/backup"
	"github.com/PedroMosquera/squadai/internal/components/copilot"
	"github.com/PedroMosquera/squadai/internal/components/memory"
	"github.com/PedroMosquera/squadai/internal/domain"
	"github.com/PedroMosquera/squadai/internal/managed"
	"github.com/PedroMosquera/squadai/internal/marker"
	"github.com/PedroMosquera/squadai/internal/planner"
)

func TestExecute_AllActionsSucceed(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	adapter := opencode.New()

	cfg := fullConfig()
	p := planner.New()
	actions, err := p.Plan(cfg, []domain.Adapter{adapter}, home, project)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}

	exec := New(
		p.ComponentInstallers(),
		p.CopilotManager(),
		project,
		cfg.Copilot,
		nil, // no backup store
	)

	report, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if !report.Success {
		for _, s := range report.Steps {
			if s.Status == domain.StepFailed {
				t.Errorf("step %q failed: %s", s.Action.ID, s.Error)
			}
		}
		t.Fatal("expected all steps to succeed")
	}

	// Verify files were created.
	memoryPath := filepath.Join(project, "AGENTS.md") // OpenCode memory targets project-level
	if _, err := os.Stat(memoryPath); err != nil {
		t.Errorf("memory file not created: %v", err)
	}
	copilotPath := filepath.Join(project, copilot.CopilotInstructionsPath)
	if _, err := os.Stat(copilotPath); err != nil {
		t.Errorf("copilot instructions not created: %v", err)
	}
}

func TestExecute_SkipActionsSucceed(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	adapter := opencode.New()

	// Pre-create everything so plan returns all skips.
	memoryPath := filepath.Join(project, "AGENTS.md") // OpenCode memory targets project-level
	memContent := marker.InjectSection("", "memory", memory.ProtocolTemplate())
	if err := os.WriteFile(memoryPath, []byte(memContent), 0644); err != nil {
		t.Fatal(err)
	}

	copilotPath := filepath.Join(project, copilot.CopilotInstructionsPath)
	if err := os.MkdirAll(filepath.Dir(copilotPath), 0755); err != nil {
		t.Fatal(err)
	}
	copilotContent := marker.InjectSection("", copilot.SectionID, copilot.TemplateContent("standard"))
	if err := os.WriteFile(copilotPath, []byte(copilotContent), 0644); err != nil {
		t.Fatal(err)
	}

	cfg := fullConfig()
	p := planner.New()
	actions, _ := p.Plan(cfg, []domain.Adapter{adapter}, home, project)

	exec := New(
		p.ComponentInstallers(),
		p.CopilotManager(),
		project,
		cfg.Copilot,
		nil,
	)

	report, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if !report.Success {
		t.Fatal("skip actions should succeed")
	}
	for _, s := range report.Steps {
		if s.Action.Action != domain.ActionSkip {
			t.Errorf("expected all actions to be skip, got %q for %q", s.Action.Action, s.Action.ID)
		}
	}
}

func TestExecute_UnknownComponent_RecordsFailure(t *testing.T) {
	project := t.TempDir()

	actions := []domain.PlannedAction{
		{
			ID:        "unknown-action",
			Component: domain.ComponentID("nonexistent"),
			Action:    domain.ActionCreate,
		},
	}

	exec := New(
		map[domain.ComponentID]domain.ComponentInstaller{},
		copilot.New(),
		project,
		domain.CopilotConfig{InstructionsTemplate: "standard"},
		nil,
	)

	report, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if report.Success {
		t.Fatal("should fail for unknown component")
	}
	if len(report.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(report.Steps))
	}
	if report.Steps[0].Status != domain.StepFailed {
		t.Errorf("step status = %q, want failed", report.Steps[0].Status)
	}
}

func TestExecute_ContinuesAfterFailure_NoBackup(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	adapter := opencode.New()

	cfg := fullConfig()
	p := planner.New()
	actions, _ := p.Plan(cfg, []domain.Adapter{adapter}, home, project)

	// Prepend a broken action — executor should continue with the rest (no backup).
	broken := domain.PlannedAction{
		ID:        "broken",
		Component: domain.ComponentID("ghost"),
		Action:    domain.ActionCreate,
	}
	allActions := append([]domain.PlannedAction{broken}, actions...)

	exec := New(
		p.ComponentInstallers(),
		p.CopilotManager(),
		project,
		cfg.Copilot,
		nil, // no backup — legacy continue-on-failure behavior
	)

	report, err := exec.Execute(allActions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if report.Success {
		t.Fatal("report should not be successful when a step fails")
	}

	// The broken step should fail, but the rest should succeed.
	if report.Steps[0].Status != domain.StepFailed {
		t.Error("first step should fail")
	}

	successCount := 0
	for _, s := range report.Steps[1:] {
		if s.Status == domain.StepSuccess {
			successCount++
		}
	}
	if successCount == 0 {
		t.Error("remaining steps should have succeeded")
	}
}

func TestExecute_EmptyPlan(t *testing.T) {
	exec := New(nil, copilot.New(), t.TempDir(), domain.CopilotConfig{InstructionsTemplate: "standard"}, nil)
	report, err := exec.Execute(nil)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if !report.Success {
		t.Error("empty plan should succeed")
	}
	if len(report.Steps) != 0 {
		t.Errorf("expected 0 steps, got %d", len(report.Steps))
	}
}

func TestExecute_WithBackup_StopsOnFailureAndRollsBack(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	backupDir := t.TempDir()
	adapter := opencode.New()

	// Pre-create the memory file at project-level with known content.
	memoryPath := filepath.Join(project, "AGENTS.md")
	originalContent := "# Original user content\n"
	if err := os.WriteFile(memoryPath, []byte(originalContent), 0644); err != nil {
		t.Fatal(err)
	}

	store := backup.NewStore(backupDir)

	// Build a plan: first a real create action, then a broken action.
	cfg := fullConfig()
	p := planner.New()
	actions, _ := p.Plan(cfg, []domain.Adapter{adapter}, home, project)

	// Append a broken action after the real ones.
	broken := domain.PlannedAction{
		ID:          "broken",
		Component:   domain.ComponentID("ghost"),
		Action:      domain.ActionCreate,
		TargetPath:  filepath.Join(project, "ghost.txt"),
		Description: "broken action",
	}
	allActions := append(actions, broken)

	exec := New(
		p.ComponentInstallers(),
		p.CopilotManager(),
		project,
		cfg.Copilot,
		store,
	)

	report, err := exec.Execute(allActions)
	if err != nil {
		t.Fatalf("execute returned error: %v", err)
	}

	if report.Success {
		t.Fatal("report should not be successful")
	}

	if report.BackupID == "" {
		t.Fatal("backup ID should be set")
	}

	// The broken action should be the last executed one (failed).
	// Previous successful actions should have been executed, then rollback
	// restores the original files.
	hasRolledBack := false
	for _, s := range report.Steps {
		if s.Status == domain.StepRolledBack {
			hasRolledBack = true
		}
	}
	// The broken action is last in the list, so there are no remaining
	// actions to mark as rolled_back. But the files should be restored.
	_ = hasRolledBack

	// Verify the original file was restored.
	data, err := os.ReadFile(memoryPath)
	if err != nil {
		t.Fatalf("read prompt file: %v", err)
	}
	if string(data) != originalContent {
		t.Errorf("prompt file content = %q, want %q", string(data), originalContent)
	}

	// Verify manifest was updated.
	manifest, err := store.Get(report.BackupID)
	if err != nil {
		t.Fatalf("get manifest: %v", err)
	}
	if manifest.Status != "rolled_back" {
		t.Errorf("manifest status = %q, want rolled_back", manifest.Status)
	}
}

func TestExecute_WithBackup_FailureInMiddle_RemainingRolledBack(t *testing.T) {
	project := t.TempDir()
	backupDir := t.TempDir()

	store := backup.NewStore(backupDir)

	// Three actions: success, broken, pending.
	actions := []domain.PlannedAction{
		{
			ID:          "copilot-instructions",
			Action:      domain.ActionCreate,
			TargetPath:  filepath.Join(project, ".github", "copilot-instructions.md"),
			Description: "create copilot instructions",
		},
		{
			ID:          "broken",
			Component:   domain.ComponentID("ghost"),
			Action:      domain.ActionCreate,
			TargetPath:  filepath.Join(project, "ghost.txt"),
			Description: "broken action",
		},
		{
			ID:          "would-run",
			Component:   domain.ComponentID("another"),
			Action:      domain.ActionCreate,
			TargetPath:  filepath.Join(project, "another.txt"),
			Description: "this should not run",
		},
	}

	exec := New(
		map[domain.ComponentID]domain.ComponentInstaller{},
		copilot.New(),
		project,
		domain.CopilotConfig{InstructionsTemplate: "standard"},
		store,
	)

	report, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if report.Success {
		t.Fatal("should not succeed")
	}

	if len(report.Steps) != 3 {
		t.Fatalf("expected 3 steps, got %d", len(report.Steps))
	}

	// First action: success (copilot instructions).
	if report.Steps[0].Status != domain.StepSuccess {
		t.Errorf("step 0 status = %q, want success", report.Steps[0].Status)
	}

	// Second action: failed (broken).
	if report.Steps[1].Status != domain.StepFailed {
		t.Errorf("step 1 status = %q, want failed", report.Steps[1].Status)
	}

	// Third action: rolled_back (never executed).
	if report.Steps[2].Status != domain.StepRolledBack {
		t.Errorf("step 2 status = %q, want rolled_back", report.Steps[2].Status)
	}
}

func TestExecute_WithBackup_AllSucceed(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	backupDir := t.TempDir()
	adapter := opencode.New()

	store := backup.NewStore(backupDir)

	cfg := fullConfig()
	p := planner.New()
	actions, err := p.Plan(cfg, []domain.Adapter{adapter}, home, project)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}

	exec := New(
		p.ComponentInstallers(),
		p.CopilotManager(),
		project,
		cfg.Copilot,
		store,
	)

	report, execErr := exec.Execute(actions)
	if execErr != nil {
		t.Fatalf("execute: %v", execErr)
	}

	if !report.Success {
		for _, s := range report.Steps {
			if s.Status == domain.StepFailed {
				t.Errorf("step %q failed: %s", s.Action.ID, s.Error)
			}
		}
		t.Fatal("all steps should succeed")
	}

	if report.BackupID == "" {
		t.Error("backup ID should be set even when all succeed")
	}

	// Verify backup manifest is "complete" (no rollback).
	manifest, _ := store.Get(report.BackupID)
	if manifest.Status != "complete" {
		t.Errorf("manifest status = %q, want complete", manifest.Status)
	}
}

// ─── ActionDelete ─────────────────────────────────────────────────────────────

// TestExecute_ActionDelete_RemovesFile verifies that an ActionDelete action
// removes the target file from disk.
func TestExecute_ActionDelete_RemovesFile(t *testing.T) {
	project := t.TempDir()

	// Create a file that the delete action should remove.
	target := filepath.Join(project, "stale-file.md")
	if err := os.WriteFile(target, []byte("stale content"), 0644); err != nil {
		t.Fatal(err)
	}

	actions := []domain.PlannedAction{
		{
			ID:          "opencode-stale-cleanup",
			Agent:       domain.AgentOpenCode,
			Action:      domain.ActionDelete,
			TargetPath:  target,
			Description: "remove stale file for disabled adapter",
		},
	}

	exec := New(
		map[domain.ComponentID]domain.ComponentInstaller{},
		copilot.New(),
		project,
		domain.CopilotConfig{},
		nil,
	)

	report, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if !report.Success {
		t.Fatalf("expected success, got failure: %v", report.Steps[0].Error)
	}

	if len(report.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(report.Steps))
	}

	if report.Steps[0].Status != domain.StepSuccess {
		t.Errorf("step status = %q, want success", report.Steps[0].Status)
	}

	// Verify the file was actually removed.
	if _, err := os.Stat(target); !os.IsNotExist(err) {
		t.Errorf("expected file %q to be removed, but it still exists", target)
	}
}

// TestExecute_ActionDelete_NonexistentFile_NoError verifies that an ActionDelete
// action on a file that doesn't exist succeeds (idempotent).
func TestExecute_ActionDelete_NonexistentFile_NoError(t *testing.T) {
	project := t.TempDir()

	// Target path does NOT exist on disk.
	target := filepath.Join(project, "nonexistent-file.md")

	actions := []domain.PlannedAction{
		{
			ID:          "opencode-stale-cleanup",
			Agent:       domain.AgentOpenCode,
			Action:      domain.ActionDelete,
			TargetPath:  target,
			Description: "remove stale file (idempotent)",
		},
	}

	exec := New(
		map[domain.ComponentID]domain.ComponentInstaller{},
		copilot.New(),
		project,
		domain.CopilotConfig{},
		nil,
	)

	report, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}

	if !report.Success {
		t.Errorf("expected success for delete of nonexistent file, got failure: %v", report.Steps[0].Error)
	}

	if len(report.Steps) != 1 {
		t.Fatalf("expected 1 step, got %d", len(report.Steps))
	}

	if report.Steps[0].Status != domain.StepSuccess {
		t.Errorf("step status = %q, want success", report.Steps[0].Status)
	}
}

// ─── File tracking (managed.TrackCreatedFile integration) ────────────────────

// TestExecute_ActionCreate_TracksFile verifies that a successful ActionCreate
// records the target file in the managed sidecar.
func TestExecute_ActionCreate_TracksFile(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	adapter := opencode.New()

	cfg := fullConfig()
	p := planner.New()
	actions, err := p.Plan(cfg, []domain.Adapter{adapter}, home, project)
	if err != nil {
		t.Fatalf("plan: %v", err)
	}

	// Keep only ActionCreate steps to isolate the test.
	var creates []domain.PlannedAction
	for _, a := range actions {
		if a.Action == domain.ActionCreate {
			creates = append(creates, a)
		}
	}
	if len(creates) == 0 {
		t.Fatal("expected plan to produce ActionCreate steps, got none")
	}

	exec := New(p.ComponentInstallers(), p.CopilotManager(), project, cfg.Copilot, nil)
	report, err := exec.Execute(creates)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if !report.Success {
		t.Fatalf("expected success")
	}

	tracked, err := managed.ListCreatedFiles(project)
	if err != nil {
		t.Fatalf("list created files: %v", err)
	}
	if len(tracked) == 0 {
		t.Fatal("expected at least one file to be tracked after ActionCreate")
	}

	// Every tracked path should exist on disk relative to project.
	for _, rel := range tracked {
		full := filepath.Join(project, rel)
		if _, statErr := os.Stat(full); statErr != nil {
			t.Errorf("tracked file %q does not exist: %v", rel, statErr)
		}
	}
}

// TestExecute_ActionUpdate_DoesNotTrack verifies that ActionUpdate steps do NOT
// add entries to the created-files list.
func TestExecute_ActionUpdate_DoesNotTrack(t *testing.T) {
	home := t.TempDir()
	project := t.TempDir()
	adapter := opencode.New()

	cfg := fullConfig()
	p := planner.New()

	// Run a first apply so the files exist — next plan will produce ActionUpdate.
	actions, err := p.Plan(cfg, []domain.Adapter{adapter}, home, project)
	if err != nil {
		t.Fatalf("plan (first): %v", err)
	}
	exec := New(p.ComponentInstallers(), p.CopilotManager(), project, cfg.Copilot, nil)
	if _, err := exec.Execute(actions); err != nil {
		t.Fatalf("execute (first): %v", err)
	}

	// Clear the sidecar so we get a clean slate for the update run.
	if err := managed.DeleteSidecar(project); err != nil {
		t.Fatalf("delete sidecar: %v", err)
	}

	// Plan again — existing files should now produce ActionUpdate (or ActionSkip).
	actions2, err := p.Plan(cfg, []domain.Adapter{adapter}, home, project)
	if err != nil {
		t.Fatalf("plan (second): %v", err)
	}

	exec2 := New(p.ComponentInstallers(), p.CopilotManager(), project, cfg.Copilot, nil)
	if _, err := exec2.Execute(actions2); err != nil {
		t.Fatalf("execute (second): %v", err)
	}

	tracked, err := managed.ListCreatedFiles(project)
	if err != nil {
		t.Fatalf("list created files: %v", err)
	}
	// ActionUpdate / ActionSkip steps should NOT populate created_files.
	for _, a := range actions2 {
		if a.Action == domain.ActionUpdate || a.Action == domain.ActionSkip {
			for _, tf := range tracked {
				rel, _ := filepath.Rel(project, a.TargetPath)
				if tf == rel {
					t.Errorf("update/skip action for %q was incorrectly tracked as created", rel)
				}
			}
		}
	}
}

// ─── Event emission tests ────────────────────────────────────────────────────

// TestExecute_EmitsEvents_ThreeSkipActions verifies that executing 3 skip
// actions emits: PipelineStart + 3*(StepStart+StepSkipped) + PipelineDone.
func TestExecute_EmitsEvents_ThreeSkipActions(t *testing.T) {
	project := t.TempDir()

	actions := []domain.PlannedAction{
		{ID: "a1", Action: domain.ActionSkip, Component: domain.ComponentMemory, Agent: domain.AgentOpenCode},
		{ID: "a2", Action: domain.ActionSkip, Component: domain.ComponentRules, Agent: domain.AgentOpenCode},
		{ID: "a3", Action: domain.ActionSkip, Component: domain.ComponentSettings, Agent: domain.AgentOpenCode},
	}

	ch := make(chan Event, 20)
	sink := NewChannelSink(ch, true)

	exec := New(nil, copilot.New(), project, domain.CopilotConfig{}, nil)
	exec.WithSink(sink)
	_, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	close(ch)

	var events []Event
	for ev := range ch {
		events = append(events, ev)
	}

	// Expected: PipelineStart + 3*(StepStart + StepSkipped) + PipelineDone = 8 events.
	wantLen := 1 + 3*2 + 1
	if len(events) != wantLen {
		t.Fatalf("expected %d events, got %d", wantLen, len(events))
	}

	if events[0].Type != EventPipelineStart {
		t.Errorf("event[0] type = %v, want EventPipelineStart", events[0].Type)
	}
	if events[0].Total != 3 {
		t.Errorf("PipelineStart.Total = %d, want 3", events[0].Total)
	}
	if events[len(events)-1].Type != EventPipelineDone {
		t.Errorf("last event type = %v, want EventPipelineDone", events[len(events)-1].Type)
	}

	var starts, skips int
	for _, ev := range events {
		switch ev.Type {
		case EventStepStart:
			starts++
		case EventStepSkipped:
			skips++
		}
	}
	if starts != 3 {
		t.Errorf("expected 3 StepStart events, got %d", starts)
	}
	if skips != 3 {
		t.Errorf("expected 3 StepSkipped events, got %d", skips)
	}
}

// TestExecute_EmitsEvents_StepFailed verifies that a failed action emits
// EventStepFailed with a non-nil Err, then EventPipelineDone after the loop.
func TestExecute_EmitsEvents_StepFailed(t *testing.T) {
	project := t.TempDir()

	actions := []domain.PlannedAction{
		{
			ID:        "broken",
			Component: domain.ComponentID("ghost"),
			Action:    domain.ActionCreate,
			Agent:     domain.AgentOpenCode,
		},
	}

	ch := make(chan Event, 20)
	sink := NewChannelSink(ch, true)

	exec := New(
		map[domain.ComponentID]domain.ComponentInstaller{},
		copilot.New(),
		project,
		domain.CopilotConfig{},
		nil,
	)
	exec.WithSink(sink)
	_, err := exec.Execute(actions)
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	close(ch)

	var events []Event
	for ev := range ch {
		events = append(events, ev)
	}

	// Expected: PipelineStart + StepStart + StepFailed + PipelineDone = 4.
	if len(events) != 4 {
		t.Fatalf("expected 4 events, got %d: %v", len(events), events)
	}

	failedIdx := -1
	for i, ev := range events {
		if ev.Type == EventStepFailed {
			failedIdx = i
		}
	}
	if failedIdx < 0 {
		t.Fatal("expected at least one EventStepFailed")
	}
	if events[failedIdx].Err == nil {
		t.Error("EventStepFailed should carry a non-nil Err")
	}

	if events[len(events)-1].Type != EventPipelineDone {
		t.Errorf("last event should be EventPipelineDone, got %v", events[len(events)-1].Type)
	}
}

// TestExecute_EmitsEvents_Index_Total verifies Index and Total fields are correct.
func TestExecute_EmitsEvents_Index_Total(t *testing.T) {
	project := t.TempDir()
	total := 4

	actions := make([]domain.PlannedAction, total)
	for i := range actions {
		actions[i] = domain.PlannedAction{
			ID:     fmt.Sprintf("a%d", i),
			Action: domain.ActionSkip,
		}
	}

	ch := make(chan Event, 32)
	sink := NewChannelSink(ch, true)
	exec := New(nil, copilot.New(), project, domain.CopilotConfig{}, nil)
	exec.WithSink(sink)
	_, _ = exec.Execute(actions)
	close(ch)

	for ev := range ch {
		if ev.Type == EventPipelineStart || ev.Type == EventPipelineDone {
			if ev.Total != total {
				t.Errorf("%v.Total = %d, want %d", ev.Type, ev.Total, total)
			}
			continue
		}
		if ev.Total != total {
			t.Errorf("event.Total = %d, want %d", ev.Total, total)
		}
		if ev.Index < 0 || ev.Index >= total {
			t.Errorf("event.Index = %d out of range [0, %d)", ev.Index, total)
		}
	}
}

// ─── Helpers ────────────────────────────────────────────────────────────────

func fullConfig() *domain.MergedConfig {
	return &domain.MergedConfig{
		Mode: domain.ModeTeam,
		Adapters: map[string]domain.AdapterConfig{
			"opencode": {Enabled: true},
		},
		Components: map[string]domain.ComponentConfig{
			string(domain.ComponentEfficiency): {Enabled: false},
			"memory": {Enabled: true},
		},
		Copilot: domain.CopilotConfig{
			InstructionsTemplate: "standard",
		},
	}
}

// carelessInstaller writes without looking for links.
type carelessInstaller struct{ domain.ComponentInstaller }

func (carelessInstaller) Apply(action domain.PlannedAction) error {
	if action.ProjectDir == "" {
		return errors.New("fileutil cannot check a write without the project")
	}
	if err := os.MkdirAll(filepath.Dir(action.TargetPath), 0o755); err != nil {
		return err
	}
	return os.WriteFile(action.TargetPath, []byte("squadai"), 0o644)
}

func TestExecute_NoInstallerCanLeaveTheProject(t *testing.T) {
	project, outside := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "file"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"folder": outside, "file": filepath.Join(outside, "file")} {
		if err := os.Symlink(target, filepath.Join(project, name)); err != nil {
			t.Skipf("no symbolic links here: %v", err)
		}
	}
	in := func(name string) string { return filepath.Join(project, filepath.FromSlash(name)) }
	plan := []domain.PlannedAction{
		{ID: "a", Component: domain.ComponentRules, Action: domain.ActionUpdate, TargetPath: in("file")},
		{ID: "b", Component: domain.ComponentRules, Action: domain.ActionCreate, TargetPath: in("folder/new/x")},
		{ID: "c", Component: domain.ComponentRules, Action: domain.ActionDelete, TargetPath: in("folder/file")},
		{ID: "d", Component: domain.ComponentRules, Action: domain.ActionCreate, TargetPath: in("plain")},
	}
	installers := map[domain.ComponentID]domain.ComponentInstaller{domain.ComponentRules: carelessInstaller{}}
	report, err := New(installers, nil, project, domain.CopilotConfig{}, backup.NewStore(t.TempDir())).Execute(plan)
	if err != nil || !report.Success {
		t.Fatalf("the rest must go on: %v %+v", err, report)
	}
	for _, step := range report.Steps[:3] {
		if step.Action.Mode != domain.ModeLeftAlone || step.Action.Action != domain.ActionSkip {
			t.Errorf("%s must be left alone, got %+v", step.Action.TargetPath, step.Action)
		}
	}
	if body, _ := os.ReadFile(filepath.Join(outside, "file")); string(body) != "mine" {
		t.Errorf("the file outside holds %q", body)
	}
	if entries, _ := os.ReadDir(outside); len(entries) != 1 {
		t.Errorf("the folder outside holds %v", entries)
	}
	if body, _ := os.ReadFile(in("plain")); string(body) != "squadai" {
		t.Errorf("the plain file holds %q", body)
	}
}
