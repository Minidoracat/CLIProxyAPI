package helps

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/MoeForge/moego/ojson"
	"github.com/router-for-me/CLIProxyAPI/v8/internal/config"
	cliproxyexecutor "github.com/router-for-me/CLIProxyAPI/v8/sdk/cliproxy/executor"
)

func TestApplyPayloadConfigWithRoot_OverrideFileSetsFileContents(t *testing.T) {
	dir := t.TempDir()
	promptPath := filepath.Join(dir, "system-prompt.md")
	if err := os.WriteFile(promptPath, []byte("file prompt\nsecond line"), 0o600); err != nil {
		t.Fatalf("write prompt file: %v", err)
	}

	cfg := &config.Config{
		Payload: config.PayloadConfig{
			OverrideFile: []config.PayloadRule{
				{
					Models: []config.PayloadModelRule{{Name: "gpt-*", Protocol: "codex"}},
					Params: map[string]any{"instructions": promptPath},
				},
			},
		},
	}

	payload := []byte(`{"model":"gpt-5.5","instructions":"old prompt","input":"hello"}`)
	out := ApplyPayloadConfigWithRoot(cfg, "gpt-5.5", "codex", "", payload, nil, "", "")

	if got := ojson.GetBytes(out, "instructions").String(); got != "file prompt\nsecond line" {
		t.Fatalf("instructions = %q, want file contents", got)
	}
}

func TestApplyPayloadConfigWithRoot_DefaultFileKeepsExistingInstructions(t *testing.T) {
	dir := t.TempDir()
	promptPath := filepath.Join(dir, "system-prompt.md")
	if err := os.WriteFile(promptPath, []byte("file prompt"), 0o600); err != nil {
		t.Fatalf("write prompt file: %v", err)
	}

	cfg := &config.Config{
		Payload: config.PayloadConfig{
			DefaultFile: []config.PayloadRule{
				{
					Models: []config.PayloadModelRule{{Name: "gpt-*", Protocol: "codex"}},
					Params: map[string]any{"instructions": promptPath},
				},
			},
		},
	}

	payload := []byte(`{"model":"gpt-5.5","instructions":"client prompt","input":"hello"}`)
	out := ApplyPayloadConfigWithRoot(cfg, "gpt-5.5", "codex", "", payload, nil, "", "")

	if got := ojson.GetBytes(out, "instructions").String(); got != "client prompt" {
		t.Fatalf("instructions = %q, want original client prompt", got)
	}
}

func TestPayloadFileRulesResolveQueryPaths(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keep.txt")
	if errWrite := os.WriteFile(path, []byte("all"), 0o600); errWrite != nil {
		t.Fatal(errWrite)
	}
	rules := []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "gpt-*", Protocol: "codex"}},
		Params: map[string]any{`context_management.edits.#(type=="clear_thinking_20251015")#.keep`: path},
	}}
	for _, mode := range []string{"default-file", "override-file"} {
		t.Run(mode, func(t *testing.T) {
			cfg := &config.Config{}
			if mode == "default-file" {
				cfg.Payload.DefaultFile = rules
			} else {
				cfg.Payload.OverrideFile = rules
			}
			payload := []byte(`{"context_management":{"edits":[{"type":"clear_thinking_20251015","keep":"client"},{"type":"clear_thinking_20251015"}]}}`)
			out, touched := ApplyPayloadConfigWithRequestTracked(cfg, "gpt-5.5", "codex", "", "", payload, nil, "", "", nil, "context_management")
			wantFirst := "all"
			if mode == "default-file" {
				wantFirst = "client"
			}
			if got := ojson.GetBytes(out, "context_management.edits.0.keep").String(); got != wantFirst {
				t.Fatalf("first keep = %q, want %q", got, wantFirst)
			}
			if got := ojson.GetBytes(out, "context_management.edits.1.keep").String(); got != "all" {
				t.Fatalf("missing keep = %q, want file contents", got)
			}
			if !touched {
				t.Fatal("applied file rule did not claim context management")
			}

			unmatched := []byte(`{"context_management":{"edits":[{"type":"other"}]}}`)
			out, touched = ApplyPayloadConfigWithRequestTracked(cfg, "gpt-5.5", "codex", "", "", unmatched, nil, "", "", nil, "context_management")
			if touched || !bytes.Equal(out, unmatched) {
				t.Fatalf("unmatched query changed payload ownership: touched=%v, payload=%s", touched, out)
			}
		})
	}
}

func TestPayloadFileRulesSkipUnreadableFile(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "missing.md")
	rules := []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "gpt-*"}},
		Params: map[string]any{"instructions": missing, "metadata.note": "  "},
	}}
	for _, mode := range []string{"default-file", "override-file"} {
		t.Run(mode, func(t *testing.T) {
			cfg := &config.Config{}
			if mode == "default-file" {
				cfg.Payload.DefaultFile = rules
			} else {
				cfg.Payload.OverrideFile = rules
			}
			payload := []byte(`{"model":"gpt-5.5","input":"hello"}`)
			out, touched := ApplyPayloadConfigWithRequestTracked(cfg, "gpt-5.5", "codex", "", "", payload, nil, "", "", nil, "instructions")
			if touched || !bytes.Equal(out, payload) {
				t.Fatalf("unreadable file rule changed payload: touched=%v, payload=%s", touched, out)
			}
		})
	}
}

func TestNeedsOriginalPayloadSnapshotFileOnlyRules(t *testing.T) {
	rules := []config.PayloadRule{{
		Models: []config.PayloadModelRule{{Name: "gpt-*"}},
		Params: map[string]any{"instructions": "/unused"},
	}}
	defaultFile := &config.Config{Payload: config.PayloadConfig{DefaultFile: rules}}
	overrideFile := &config.Config{Payload: config.PayloadConfig{OverrideFile: rules}}
	for _, tt := range []struct {
		name      string
		cfg       *config.Config
		model     string
		wantFull  bool
		wantTools bool
	}{
		{"default file", defaultFile, "gpt-5.5", true, false},
		{"override file", overrideFile, "gpt-5.5", false, true},
		{"no match", defaultFile, "other", false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			req := cliproxyexecutor.Request{Model: tt.model}
			full, tools := NeedsOriginalPayloadSnapshot(tt.cfg, "codex", tt.model, "codex", req, cliproxyexecutor.Options{}, nil)
			if full != tt.wantFull || tools != tt.wantTools {
				t.Fatalf("snapshot = (%v, %v), want (%v, %v)", full, tools, tt.wantFull, tt.wantTools)
			}
		})
	}
}

func TestPayloadFinalizerFileRulesUseOriginalAndTrackOverrides(t *testing.T) {
	dir := t.TempDir()
	defaultPath := filepath.Join(dir, "default.md")
	overridePath := filepath.Join(dir, "override.md")
	if errWrite := os.WriteFile(defaultPath, []byte("default from file"), 0o600); errWrite != nil {
		t.Fatal(errWrite)
	}
	if errWrite := os.WriteFile(overridePath, []byte("override from file"), 0o600); errWrite != nil {
		t.Fatal(errWrite)
	}
	models := []config.PayloadModelRule{{Name: "gpt-4o"}}
	cfg := &config.Config{Payload: config.PayloadConfig{
		DefaultFile: []config.PayloadRule{{Models: models, Params: map[string]any{"instructions": defaultPath, "present": defaultPath}}},
		// Override wins over the built-in value and is later replaced by the file rule.
		Override:     []config.PayloadRule{{Models: models, Params: map[string]any{"system": "inline"}}},
		OverrideFile: []config.PayloadRule{{Models: models, Params: map[string]any{"system": overridePath}}},
	}}
	original := []byte(`{"model":"gpt-4o","present":"caller"}`)
	req := cliproxyexecutor.Request{Model: "gpt-4o", Payload: original}
	ctx := WithPayloadFinalizer(context.Background(), NewPayloadFinalizer(cfg, "openai", "gpt-4o", "openai", "", original, req, cliproxyexecutor.Options{}))

	doc := ojson.NewDoc([]byte(`{"model":"gpt-4o","present":"caller","instructions":"built-in","system":"built-in"}`))
	FinalizePayloadDoc(ctx, doc)
	out := doc.Bytes()

	if got := ojson.GetBytes(out, "instructions").String(); got != "default from file" {
		t.Fatalf("instructions = %q, want default file contents (absent from original)", got)
	}
	if got := ojson.GetBytes(out, "present").String(); got != "caller" {
		t.Fatalf("present = %q, want caller value", got)
	}
	if got := ojson.GetBytes(out, "system").String(); got != "override from file" {
		t.Fatalf("system = %q, want override file contents", got)
	}
	if !PayloadOverridesPath(ctx, "system") {
		t.Fatal("override-file write was not recorded as an override")
	}
	if PayloadOverridesPath(ctx, "instructions") {
		t.Fatal("default-file write must not be recorded as an override")
	}
}
