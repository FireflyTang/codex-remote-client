package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func testMetadata() schemaMetadata {
	return schemaMetadata{
		Module: protocolModule, ReleaseVersion: "v1.0.0", SourceCommit: strings.Repeat("a", 40),
		DescriptorSHA256: strings.Repeat("b", 64), WireVersion: "1.0",
		WebsocketSubprotocol: "codex-remote.v1.protojson",
	}
}

func TestRenderSchemaIsDeterministicAndRecursive(t *testing.T) {
	first, err := schemaFromDescriptors(testMetadata())
	if err != nil {
		t.Fatal(err)
	}
	second, err := schemaFromDescriptors(testMetadata())
	if err != nil {
		t.Fatal(err)
	}
	firstBytes, err := renderSchema(first)
	if err != nil {
		t.Fatal(err)
	}
	secondBytes, err := renderSchema(second)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(firstBytes, secondBytes) {
		t.Fatal("descriptor schema rendering is not deterministic")
	}
	frame := first.Messages[first.Root]
	if frame.Fields["request"].Type.Ref != "codex.remote.v1.Request" {
		t.Fatalf("Frame.request ref = %q", frame.Fields["request"].Type.Ref)
	}
	turnOptions, ok := first.Messages["codex.remote.v1.TurnOptions"]
	if !ok || turnOptions.Fields["reasoningEffort"].ProtoName != "reasoning_effort" {
		t.Fatal("reachable TurnOptions.reasoningEffort was not generated")
	}
	if len(first.Enums["codex.remote.v1.TurnStatus"]) == 0 {
		t.Fatal("reachable TurnStatus enum was not generated")
	}
}

func TestCompareGeneratedRejectsMismatch(t *testing.T) {
	if err := compareGenerated([]byte("same"), []byte("same")); err != nil {
		t.Fatalf("equal generated files rejected: %v", err)
	}
	err := compareGenerated([]byte("old"), []byte("new"))
	if err == nil || !strings.Contains(err.Error(), "stale") || !strings.Contains(err.Error(), "-write") {
		t.Fatalf("mismatch error = %v", err)
	}
}

func TestReadLockFailsClosedOnUnknownOrEmptyFields(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, lockFilename)
	unknown := `{"module":"` + protocolModule + `","releaseVersion":"v1.0.0","sourceCommit":"a","descriptorSha256":"b","wireVersion":"1.0","websocketSubprotocol":"p","extra":true}`
	if err := os.WriteFile(path, []byte(unknown), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readLock(path); err == nil || !strings.Contains(err.Error(), "unknown field") {
		t.Fatalf("unknown lock field error = %v", err)
	}
	empty := `{"module":"` + protocolModule + `","releaseVersion":"","sourceCommit":"a","descriptorSha256":"b","wireVersion":"1.0","websocketSubprotocol":"p"}`
	if err := os.WriteFile(path, []byte(empty), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readLock(path); err == nil || !strings.Contains(err.Error(), "releaseVersion") {
		t.Fatalf("empty lock field error = %v", err)
	}
}
