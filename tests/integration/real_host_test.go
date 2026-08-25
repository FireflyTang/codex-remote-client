// Package integration exercises the released CLI over a real Host boundary.
// It deliberately has no product-package imports: the only client boundary is
// the built binary and a loopback TCP forwarder.
package integration

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const optIn = "CODEX_REMOTE_INTEGRATION"

type scenario struct {
	t          *testing.T
	dir        string
	client     string
	url        string
	runID      string
	seq        int
	lastStderr string
}

func TestRealHostSmoke(t *testing.T) {
	s := newScenario(t)
	host := s.call("get-host")
	getHost := object(host, "getHost")
	// Protocol version belongs to ServerHello, which the CLI reports on its
	// connection diagnostic; GetHost itself proves the ready Host boundary.
	if !strings.Contains(s.lastStderr, "protocol 1.1.2") {
		t.Fatalf("ServerHello did not negotiate protocol 1.1.2:\n%s", s.lastStderr)
	}
	if stringAt(getHost, "host", "runtime", "status") != "RUNTIME_STATUS_READY" {
		t.Fatalf("Host is not READY: %v", getHost)
	}
	if _, ok := getHost["capabilities"]; !ok {
		t.Fatalf("GetHost omitted capabilities: %v", getHost)
	}
	s.call("list-directories", "--parent", envOr("CODEX_REMOTE_INTEGRATION_PARENT", "/tmp"), "--page-size", "10")
	s.call("list-codexes", "--page-size", "20")
	t.Logf("SMOKE PASS evidence=%s direct_url=%s", s.dir, s.url)
}

func TestForwarderForwardsTCP(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		conn, acceptErr := upstream.Accept()
		if acceptErr != nil {
			return
		}
		defer conn.Close()
		_, _ = io.Copy(conn, conn)
	}()
	f, err := startForward(upstream.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	conn, err := net.DialTimeout("tcp", f.listener.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err := conn.Write([]byte("forward-ok")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, len("forward-ok"))
	if _, err := io.ReadFull(conn, buf); err != nil || string(buf) != "forward-ok" {
		t.Fatalf("forward response = %q, %v", buf, err)
	}
}

func TestValidateWorkspaceRoot(t *testing.T) {
	if _, err := validateWorkspaceRoot(""); err == nil {
		t.Fatal("empty workspace root unexpectedly passed")
	}
	if _, err := validateWorkspaceRoot(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing workspace root unexpectedly passed")
	}
	root := t.TempDir()
	got, err := validateWorkspaceRoot(root)
	if err != nil || got != root {
		t.Fatalf("validate workspace root = %q, %v; want %q", got, err, root)
	}
}

func TestOwnedIntegrationCWD(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "tmp", "owned-root")
	if !isOwnedIntegrationCWD(root, filepath.Join(root, "run-123")) {
		t.Fatal("direct run child should be eligible")
	}
	for _, cwd := range []string{
		root,
		filepath.Join(root, "other"),
		filepath.Join(root, "run-123", "nested"),
		filepath.Join(filepath.Dir(root), "run-123"),
	} {
		if isOwnedIntegrationCWD(root, cwd) {
			t.Fatalf("unsafe cwd unexpectedly eligible: %q", cwd)
		}
	}
}

func TestScenarioRequestIDsAreUnique(t *testing.T) {
	first := (&scenario{runID: "run-alpha"}).requestID(7, "get-host")
	second := (&scenario{runID: "run-beta"}).requestID(7, "get-host")
	if first == second {
		t.Fatalf("scenario request IDs collided: %q", first)
	}
}

func TestWorkspaceEntryPathsRemainRootCanonical(t *testing.T) {
	response := map[string]any{"listWorkspaceEntries": map[string]any{"entries": []any{
		map[string]any{"relativePath": "tree/nested/note.txt"},
	}}}
	if !hasWorkspacePath(response, "tree/nested/note.txt") {
		t.Fatal("canonical workspace-root path was not found")
	}
	if hasWorkspacePath(response, "nested/note.txt") {
		t.Fatal("directory-relative path must not be accepted as a response path")
	}
}

func TestReadZIPEntry(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tree.zip")
	makeZIP(t, path)
	data, err := readZIPEntry(path, "nested/note.txt")
	if err != nil || string(data) != "zip entry" {
		t.Fatalf("ZIP entry = %q, %v", data, err)
	}
	if _, err := readZIPEntry(path, "missing.txt"); err == nil {
		t.Fatal("missing ZIP entry unexpectedly succeeded")
	}
}

// TestRealHostFull is intentionally separate from the no-model smoke. It
// mutates only a unique workspace requested by the caller and is never run by
// ordinary go test or make check.
func TestRealHostFull(t *testing.T) {
	if os.Getenv("CODEX_REMOTE_INTEGRATION_FULL") != "1" {
		t.Skip("set CODEX_REMOTE_INTEGRATION_FULL=1 to run managed/workspace integration")
	}
	s := newScenario(t)
	workspaceRoot := requiredWorkspaceRoot(t)
	// Recover only stale sessions created by an earlier interrupted Full. This
	// runs before capability checks so a Host missing workspace support still
	// leaves no managed integration lease behind.
	s.cleanupResidualCodexes(workspaceRoot)
	defer s.cleanupResidualCodexesSafely(workspaceRoot)
	assertWorkspaceCapabilities(t, s.call("get-host"))
	workspace, err := os.MkdirTemp(workspaceRoot, "run-")
	if err != nil {
		t.Fatalf("create unique workspace below %q: %v", workspaceRoot, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workspace) })
	created := s.call("create-codex", "--cwd", workspace, "--title", "CLI integration "+filepath.Base(workspace))
	codexID := stringAt(created, "createCodex", "codex", "codexId")
	if codexID == "" {
		t.Fatalf("CreateCodex returned no codexId: %v", created)
	}
	// Register cleanup before asserting anything else about this newly-created
	// session. A failure below must never leave our lease behind.
	defer s.unmanageCleanup(codexID)
	if state := stringAt(created, "createCodex", "codex", "managementState"); state != "MANAGEMENT_STATE_MANAGED" {
		t.Fatalf("initial management state = %q, want MANAGED", state)
	}
	original := object(created, "createCodex", "codex")
	renamedTitle := "CLI integration renamed " + filepath.Base(workspace)
	renamed := s.call("rename-codex", "--codex-id", codexID, "--title", renamedTitle)
	renamedCodex := object(renamed, "renameCodex", "codex")
	for _, field := range []string{"codexId", "threadId", "cwd"} {
		if got, want := stringAt(renamedCodex, field), stringAt(original, field); got == "" || got != want {
			t.Fatalf("RenameCodex changed %s: got %q, want %q", field, got, want)
		}
	}
	if got := stringAt(renamedCodex, "title"); got != renamedTitle {
		t.Fatalf("RenameCodex title = %q, want %q", got, renamedTitle)
	}
	if listed, ok := listedCodex(s.call("list-codexes", "--page-size", "100"), codexID); !ok || stringAt(listed, "title") != renamedTitle {
		t.Fatalf("ListCodexes did not retain renamed Codex %q with title %q", codexID, renamedTitle)
	}
	if timeout := os.Getenv("CODEX_REMOTE_INTEGRATION_EXPIRING_SOON_TIMEOUT"); timeout != "" {
		duration, err := time.ParseDuration(timeout)
		if err != nil || duration <= 0 {
			t.Fatalf("CODEX_REMOTE_INTEGRATION_EXPIRING_SOON_TIMEOUT must be a positive duration: %q", timeout)
		}
		if !s.waitForManagementState(codexID, "MANAGEMENT_STATE_EXPIRING_SOON", duration) {
			t.Fatalf("management lease did not enter EXPIRING_SOON within %s", duration)
		}
	}
	isolationWorkspace, err := os.MkdirTemp(workspaceRoot, "run-")
	if err != nil {
		t.Fatalf("create isolated workspace below %q: %v", workspaceRoot, err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(isolationWorkspace) })
	isolation := s.call("create-codex", "--cwd", isolationWorkspace, "--title", "CLI integration isolated")
	isolationID := stringAt(isolation, "createCodex", "codex", "codexId")
	if isolationID == "" {
		t.Fatalf("isolated CreateCodex returned no codexId: %v", isolation)
	}
	// This must remain immediately after extracting the ID; if a Host ever
	// returns an unexpected same-cwd ID in a future variation it is still
	// registered for cleanup before any subsequent assertion.
	isolationForgotten := false
	defer func() {
		if !isolationForgotten {
			s.unmanageCleanup(isolationID)
		}
	}()
	if isolationID == codexID {
		t.Fatalf("isolated CreateCodex did not create a separate Codex: %v", isolation)
	}
	mainWorkspace := s.call("get-workspace", "--codex-id", codexID)
	isolationState := s.call("get-workspace", "--codex-id", isolationID)
	mainRoot := stringAt(mainWorkspace, "getWorkspace", "workspaceRoot")
	isolationRoot := stringAt(isolationState, "getWorkspace", "workspaceRoot")
	if mainRoot == "" || isolationRoot == "" || filepath.Clean(mainRoot) == filepath.Clean(isolationRoot) {
		t.Fatalf("isolated Codex workspace roots are not distinct: main=%q isolated=%q", mainRoot, isolationRoot)
	}
	if !isOwnedIntegrationCWD(workspaceRoot, mainRoot) || !isOwnedIntegrationCWD(workspaceRoot, isolationRoot) {
		t.Fatalf("GetWorkspace returned a root outside this Full run: main=%q isolated=%q parent=%q", mainRoot, isolationRoot, workspaceRoot)
	}

	// Management lifecycle: releasing management does not destroy the Codex or
	// disable its workspace. Only StartTurn is allowed to reclaim this same ID.
	s.call("list-history", "--codex-id", codexID)
	unmanaged := s.call("unmanage-codex", "--codex-id", codexID)
	if state := stringAt(unmanaged, "unmanageCodex", "codex", "managementState"); state != "MANAGEMENT_STATE_UNMANAGED" {
		t.Fatalf("UnmanageCodex state = %q, want UNMANAGED", state)
	}

	// Workspace remains readable/writable after Unmanage: list/read/write,
	// revision/token, regular file/ZIP upload, and download.
	state := s.call("get-workspace", "--codex-id", codexID)
	token := stringAt(state, "getWorkspace", "accessState", "quiescenceToken")
	if token == "" {
		t.Fatalf("workspace mutation is not available (missing quiescence token): %v", state)
	}
	s.call("list-workspace-entries", "--codex-id", codexID, "--directory", "")
	path := "integration.txt"
	s.call("write-workspace-text-file", "--codex-id", codexID, "--path", path, "--text", "first", "--condition", "create-only", "--expected-quiescence-token", token)
	if isolatedEntries := s.call("list-workspace-entries", "--codex-id", isolationID, "--directory", ""); hasWorkspacePath(isolatedEntries, path) {
		t.Fatalf("isolated Codex unexpectedly exposes main workspace file %q: %v", path, isolatedEntries)
	}
	// The prior token must not authorize a different, still-absent target. This
	// isolates the quiescence gate from any already-existing-file/revision path.
	s.callExpectFailure("write-stale-token", "ERROR_CODE_WORKSPACE_BUSY", "write-workspace-text-file", "--codex-id", codexID, "--path", "stale-token-target.txt", "--text", "unexpected", "--condition", "create-only", "--expected-quiescence-token", token)
	read := s.call("read-workspace-text-file", "--codex-id", codexID, "--path", path)
	revision := stringAt(read, "readWorkspaceTextFile", "entry", "revision")
	if revision == "" || stringAt(read, "readWorkspaceTextFile", "utf8Text") != "first" {
		t.Fatalf("read did not preserve text/revision: %v", read)
	}
	token = s.workspaceToken(codexID)
	s.call("write-workspace-text-file", "--codex-id", codexID, "--path", path, "--text", "second", "--condition", "replace-only", "--expected-revision", revision, "--expected-quiescence-token", token)
	if got := stringAt(s.call("read-workspace-text-file", "--codex-id", codexID, "--path", path), "readWorkspaceTextFile", "utf8Text"); got != "second" {
		t.Fatalf("replacement read = %q, want second", got)
	}
	// A current token reaches the separate optimistic-concurrency gate; the
	// revision captured before the replacement must now conflict.
	token = s.workspaceToken(codexID)
	s.callExpectFailure("write-stale-revision", "ERROR_CODE_WORKSPACE_REVISION_CONFLICT", "write-workspace-text-file", "--codex-id", codexID, "--path", path, "--text", "unexpected", "--condition", "replace-only", "--expected-revision", revision, "--expected-quiescence-token", token)

	file := filepath.Join(s.dir, "upload.txt")
	mustWrite(t, file, []byte("uploaded"))
	token = s.workspaceToken(codexID)
	s.call("upload-workspace-entry", "--codex-id", codexID, "--destination", "upload.txt", "--kind", "file", "--content-file", file, "--expected-quiescence-token", token)
	zipPath := filepath.Join(s.dir, "tree.zip")
	makeZIP(t, zipPath)
	token = s.workspaceToken(codexID)
	s.call("upload-workspace-entry", "--codex-id", codexID, "--destination", "tree", "--kind", "zip", "--content-file", zipPath, "--expected-quiescence-token", token)
	entries := s.call("list-workspace-entries", "--codex-id", codexID, "--directory", "tree/nested")
	if !hasWorkspacePath(entries, "tree/nested/note.txt") {
		t.Fatalf("ZIP nested entry missing from list: %v", entries)
	}
	if got := stringAt(s.call("read-workspace-text-file", "--codex-id", codexID, "--path", "tree/nested/note.txt"), "readWorkspaceTextFile", "utf8Text"); got != "zip entry" {
		t.Fatalf("ZIP nested text = %q, want zip entry", got)
	}
	downloadedTree := filepath.Join(s.dir, "tree-downloaded.zip")
	s.call("download-workspace-entry", "--codex-id", codexID, "--path", "tree", "--output-file", downloadedTree)
	if data, err := readZIPEntry(downloadedTree, "nested/note.txt"); err != nil || string(data) != "zip entry" {
		t.Fatalf("downloaded ZIP nested entry = %q, %v", data, err)
	}
	download := filepath.Join(s.dir, "download.txt")
	s.call("download-workspace-entry", "--codex-id", codexID, "--path", "upload.txt", "--output-file", download)
	if data, err := os.ReadFile(download); err != nil || string(data) != "uploaded" {
		t.Fatalf("download mismatch: %q %v", data, err)
	}

	// Forget is deliberately limited to the second, isolated Codex created by
	// this run. Its native session may remain resumable, but no Host record may.
	isolationUnmanaged := s.call("unmanage-codex", "--codex-id", isolationID)
	if state := stringAt(isolationUnmanaged, "unmanageCodex", "codex", "managementState"); state != "MANAGEMENT_STATE_UNMANAGED" {
		t.Fatalf("isolated UnmanageCodex state = %q, want UNMANAGED", state)
	}
	forgotten := s.call("forget-codex", "--codex-id", isolationID)
	if got := stringAt(forgotten, "forgetCodex", "codexId"); got != isolationID {
		t.Fatalf("ForgetCodex ID = %q, want %q", got, isolationID)
	}
	isolationForgotten = true
	if _, ok := listedCodex(s.call("list-codexes", "--page-size", "100"), isolationID); ok {
		t.Fatalf("forgotten isolated Codex %q remains in ListCodexes", isolationID)
	}
	s.callExpectFailure("get-forgotten-codex", "ERROR_CODE_CODEX_NOT_FOUND", "get-workspace", "--codex-id", isolationID)
	candidate, ok := sessionCandidateForCWD(s.call("list-session-candidates", "--cwd", isolationWorkspace, "--page-size", "100"), isolationWorkspace)
	if !ok {
		t.Fatalf("HOST LIFECYCLE VIOLATION: ForgetCodex left no SessionCandidate for cwd %q; v1.1.2 requires the original session to be RESUMABLE with empty managedCodexId", isolationWorkspace)
	}
	if availability := stringAt(candidate, "availability"); availability != "SESSION_AVAILABILITY_RESUMABLE" || stringAt(candidate, "managedCodexId") != "" {
		t.Fatalf("HOST LIFECYCLE VIOLATION: forgotten Codex native session candidate = %v, want RESUMABLE with empty managedCodexId", candidate)
	}

	if os.Getenv("CODEX_REMOTE_INTEGRATION_REAL_TURN") == "1" {
		turn := s.call("start-turn", "--codex-id", codexID, "--text", "Reply exactly: integration-ok. Do not use tools or modify files.")
		turnID := stringAt(turn, "startTurn", "turnId")
		if turnID == "" {
			t.Fatalf("StartTurn returned no turn ID: %v", turn)
		}
		if !s.waitForManagementState(codexID, "MANAGEMENT_STATE_MANAGED", 5*time.Second) {
			t.Fatal("StartTurn did not restore MANAGED state for the original un-managed Codex ID")
		}
		// A running Codex must close the mutation gate. Poll briefly because the
		// Host/app-server boundary is asynchronous, then stop the bounded turn.
		busy := false
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			state := s.call("get-workspace", "--codex-id", codexID)
			if stringAt(state, "getWorkspace", "accessState", "mutationStatus") == "WORKSPACE_MUTATION_STATUS_BUSY" {
				busy = true
				break
			}
		}
		if !busy {
			t.Fatal("workspace never reported BUSY while the real turn was active")
		}
		s.call("interrupt-turn", "--codex-id", codexID, "--turn-id", turnID)
		s.call("list-history", "--codex-id", codexID)
	} else {
		t.Log("REAL TURN SKIP: set CODEX_REMOTE_INTEGRATION_REAL_TURN=1 (may consume model quota)")
	}
	t.Logf("FULL PASS evidence=%s workspace=%s codex=%s", s.dir, workspace, codexID)
}

func requiredWorkspaceRoot(t *testing.T) string {
	t.Helper()
	root, err := validateWorkspaceRoot(os.Getenv("CODEX_REMOTE_INTEGRATION_WORKSPACE_ROOT"))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func validateWorkspaceRoot(raw string) (string, error) {
	if raw == "" {
		return "", fmt.Errorf("CODEX_REMOTE_INTEGRATION_WORKSPACE_ROOT is required for Full; it must be an existing directory owned by this user")
	}
	root, err := filepath.Abs(raw)
	if err != nil {
		return "", fmt.Errorf("workspace root %q: %w", raw, err)
	}
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("workspace root %q must be an existing directory: %w", root, err)
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Uid != uint32(os.Geteuid()) {
		return "", fmt.Errorf("workspace root %q must be owned by uid %d", root, os.Geteuid())
	}
	return root, nil
}

func assertWorkspaceCapabilities(t *testing.T, response map[string]any) {
	t.Helper()
	capabilities := object(response, "getHost", "capabilities")
	if !hasString(capabilities["featureIds"], "workspace") {
		t.Fatal("Full requires GetHost capabilities.featureIds to contain workspace")
	}
	workspace := object(capabilities, "workspace")
	for _, field := range []string{"maxTextFileBytes", "maxInlineUploadBytes", "maxInlineDownloadBytes", "maxArchiveExpandedBytes", "maxArchiveEntryCount"} {
		if positive(workspace[field]) == 0 {
			t.Fatalf("Full requires capabilities.workspace.%s > 0: %v", field, workspace)
		}
	}
}

func (s *scenario) workspaceToken(codexID string) string {
	token := stringAt(s.call("get-workspace", "--codex-id", codexID), "getWorkspace", "accessState", "quiescenceToken")
	if token == "" {
		s.t.Fatal("workspace token disappeared")
	}
	return token
}

func (s *scenario) waitForManagementState(codexID, want string, timeout time.Duration) bool {
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); time.Sleep(250 * time.Millisecond) {
		listed := s.call("list-codexes", "--page-size", "100")
		items, _ := object(listed, "listCodexes")["codexes"].([]any)
		for _, item := range items {
			codex, _ := item.(map[string]any)
			if stringAt(codex, "codexId") == codexID && stringAt(codex, "managementState") == want {
				return true
			}
		}
	}
	return false
}

func (s *scenario) cleanupResidualCodexes(workspaceRoot string) {
	s.t.Helper()
	listed := s.call("list-codexes", "--page-size", "100")
	items, _ := object(listed, "listCodexes")["codexes"].([]any)
	for _, item := range items {
		codex, _ := item.(map[string]any)
		id := stringAt(codex, "codexId")
		cwd := stringAt(codex, "cwd")
		title := stringAt(codex, "title")
		if id == "" || !isOwnedIntegrationCWD(workspaceRoot, cwd) || !strings.HasPrefix(title, "CLI integration") {
			continue
		}
		if stringAt(codex, "managementState") != "MANAGEMENT_STATE_UNMANAGED" {
			s.call("unmanage-codex", "--codex-id", id)
		}
	}
}

func (s *scenario) cleanupResidualCodexesSafely(workspaceRoot string) {
	s.t.Helper()
	listed, ok := s.cleanupCall("list-codexes", "--page-size", "100")
	if !ok {
		return
	}
	items, _ := object(listed, "listCodexes")["codexes"].([]any)
	for _, item := range items {
		codex, _ := item.(map[string]any)
		id := stringAt(codex, "codexId")
		cwd := stringAt(codex, "cwd")
		title := stringAt(codex, "title")
		if id != "" && isOwnedIntegrationCWD(workspaceRoot, cwd) && strings.HasPrefix(title, "CLI integration") && stringAt(codex, "managementState") != "MANAGEMENT_STATE_UNMANAGED" {
			s.unmanageCleanup(id)
		}
	}
}

// isOwnedIntegrationCWD accepts only a direct root/run-* child. A title alone
// is not safe enough, and neither is a run-looking directory outside root.
func isOwnedIntegrationCWD(workspaceRoot, cwd string) bool {
	if cwd == "" || filepath.IsAbs(cwd) != filepath.IsAbs(workspaceRoot) {
		return false
	}
	root := filepath.Clean(workspaceRoot)
	path := filepath.Clean(cwd)
	if filepath.Dir(path) != root {
		return false
	}
	return strings.HasPrefix(filepath.Base(path), "run-")
}

func newScenario(t *testing.T) *scenario {
	t.Helper()
	if os.Getenv(optIn) != "1" {
		t.Skip("real Host integration is opt-in; run make integration-smoke or set CODEX_REMOTE_INTEGRATION=1")
	}
	repo := repoRoot(t)
	workRoot := filepath.Join(repo, ".work", "integration")
	if err := os.MkdirAll(workRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(workRoot, "run-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { /* evidence is intentionally retained under .work/integration */ })
	f, err := startForward(envOr("CODEX_REMOTE_INTEGRATION_HOST", "codex-remote-linux:80"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	client := envOr("CODEX_REMOTE_INTEGRATION_CLIENT_BIN", filepath.Join(repo, ".tools", "bin", "codex-remote-client"))
	if info, err := os.Stat(client); err != nil || info.Mode()&0o111 == 0 {
		t.Fatalf("client binary %q is unavailable; run make build: %v", client, err)
	}
	return &scenario{t: t, dir: dir, client: client, url: "ws://" + f.listener.Addr().String() + "/connect", runID: filepath.Base(dir)}
}

func (s *scenario) call(command string, args ...string) map[string]any {
	s.t.Helper()
	s.seq++
	requestID := s.requestID(s.seq, command)
	deadline := "20s"
	all := append([]string{"--direct-url", s.url, "--state-dir", filepath.Join(s.dir, "state"), "--deadline", deadline, "--rpc-request-id", requestID, "--json", command}, args...)
	cmd := exec.Command(s.client, all...)
	cmd.Env = append(os.Environ(), "XDG_STATE_HOME="+filepath.Join(s.dir, "xdg"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	s.lastStderr = stderr.String()
	base := fmt.Sprintf("%02d-%s", s.seq, command)
	mustWrite(s.t, filepath.Join(s.dir, base+".stdout"), stdout.Bytes())
	mustWrite(s.t, filepath.Join(s.dir, base+".stderr"), stderr.Bytes())
	mustJSON(s.t, filepath.Join(s.dir, base+".meta.json"), map[string]any{"requestId": requestID, "command": command, "args": args, "deadline": deadline, "handshakeCompleted": strings.Contains(stderr.String(), "Connected:"), "terminalResponse": err == nil})
	if err != nil {
		if strings.Contains(stderr.String(), "deadline exceeded") && strings.Contains(stderr.String(), "Connected:") {
			s.t.Fatalf("RPC_NO_TERMINAL_AFTER_HANDSHAKE request_id=%s deadline=%s command=%s\nstderr:\n%s\nevidence=%s", requestID, deadline, command, stderr.String(), s.dir)
		}
		s.t.Fatalf("%s failed: %v\nstderr:\n%s\nstdout:\n%s\nevidence=%s", command, err, stderr.String(), stdout.String(), s.dir)
	}
	var response map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
		s.t.Fatalf("%s returned invalid JSON: %v\n%s", command, err, stdout.String())
	}
	return response
}

func (s *scenario) callExpectFailure(label, expectedProtocolCode, command string, args ...string) {
	s.t.Helper()
	s.seq++
	requestID := s.requestID(s.seq, command)
	deadline := "20s"
	all := append([]string{"--direct-url", s.url, "--state-dir", filepath.Join(s.dir, "state"), "--deadline", deadline, "--rpc-request-id", requestID, "--json", command}, args...)
	cmd := exec.Command(s.client, all...)
	cmd.Env = append(os.Environ(), "XDG_STATE_HOME="+filepath.Join(s.dir, "xdg"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	base := fmt.Sprintf("%02d-%s", s.seq, label)
	mustWrite(s.t, filepath.Join(s.dir, base+".stdout"), stdout.Bytes())
	mustWrite(s.t, filepath.Join(s.dir, base+".stderr"), stderr.Bytes())
	mustJSON(s.t, filepath.Join(s.dir, base+".meta.json"), map[string]any{"requestId": requestID, "command": command, "args": args, "deadline": deadline, "expectedProtocolError": expectedProtocolCode, "handshakeCompleted": strings.Contains(stderr.String(), "Connected:"), "terminalResponse": err != nil})
	if err == nil {
		s.t.Fatalf("%s unexpectedly succeeded\nstdout:\n%s\nevidence=%s", label, stdout.String(), s.dir)
	}
	displayCode := strings.ToLower(strings.ReplaceAll(strings.TrimPrefix(expectedProtocolCode, "ERROR_CODE_"), "_", "-"))
	if !strings.Contains(stderr.String(), displayCode) {
		s.t.Fatalf("%s error classification = %q, want protocol %s (%s)\nevidence=%s", label, stderr.String(), expectedProtocolCode, displayCode, s.dir)
	}
}

func (s *scenario) requestID(seq int, command string) string {
	return fmt.Sprintf("integration-%s-%02d-%s", s.runID, seq, command)
}

// cleanupCall has the same evidence contract as call, but never invokes Fatal:
// cleanup errors must not hide the test's original failure.
func (s *scenario) cleanupCall(command string, args ...string) (map[string]any, bool) {
	s.t.Helper()
	s.seq++
	requestID := s.requestID(s.seq, command)
	deadline := "20s"
	all := append([]string{"--direct-url", s.url, "--state-dir", filepath.Join(s.dir, "state"), "--deadline", deadline, "--rpc-request-id", requestID, "--json", command}, args...)
	cmd := exec.Command(s.client, all...)
	cmd.Env = append(os.Environ(), "XDG_STATE_HOME="+filepath.Join(s.dir, "xdg"))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	base := fmt.Sprintf("%02d-cleanup-%s", s.seq, command)
	mustWrite(s.t, filepath.Join(s.dir, base+".stdout"), stdout.Bytes())
	mustWrite(s.t, filepath.Join(s.dir, base+".stderr"), stderr.Bytes())
	mustJSON(s.t, filepath.Join(s.dir, base+".meta.json"), map[string]any{"requestId": requestID, "command": command, "args": args, "deadline": deadline, "cleanup": true, "handshakeCompleted": strings.Contains(stderr.String(), "Connected:"), "terminalResponse": err == nil})
	if err != nil {
		s.t.Errorf("cleanup %s failed (request_id=%s): %v; evidence=%s", command, requestID, err, s.dir)
		return nil, false
	}
	var response map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &response); err != nil {
		s.t.Errorf("cleanup %s invalid JSON (request_id=%s): %v; evidence=%s", command, requestID, err, s.dir)
		return nil, false
	}
	return response, true
}

func (s *scenario) unmanageCleanup(codexID string) {
	s.t.Helper()
	_, _ = s.cleanupCall("unmanage-codex", "--codex-id", codexID)
}

type forwarder struct {
	listener net.Listener
	target   string
	once     sync.Once
}

func startForward(target string) (*forwarder, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &forwarder{listener: l, target: target}
	go f.accept()
	return f, nil
}
func (f *forwarder) accept() {
	for {
		c, err := f.listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer c.Close()
			upstream, err := net.DialTimeout("tcp", f.target, 10*time.Second)
			if err != nil {
				return
			}
			defer upstream.Close()
			go io.Copy(upstream, c)
			io.Copy(c, upstream)
		}()
	}
}
func (f *forwarder) Close() error {
	var err error
	f.once.Do(func() { err = f.listener.Close() })
	return err
}

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Clean(filepath.Join(wd, "..", ".."))
}
func object(v map[string]any, keys ...string) map[string]any {
	var cur any = v
	for _, k := range keys {
		next, ok := cur.(map[string]any)[k]
		if !ok {
			return map[string]any{}
		}
		cur = next
	}
	result, _ := cur.(map[string]any)
	return result
}
func hasString(value any, want string) bool {
	items, _ := value.([]any)
	for _, item := range items {
		if got, _ := item.(string); got == want {
			return true
		}
	}
	return false
}
func positive(value any) uint64 {
	switch value := value.(type) {
	case string:
		parsed, _ := strconv.ParseUint(value, 10, 64)
		return parsed
	case float64:
		if value > 0 {
			return uint64(value)
		}
	}
	return 0
}
func hasWorkspacePath(response map[string]any, want string) bool {
	items, _ := object(response, "listWorkspaceEntries")["entries"].([]any)
	for _, item := range items {
		entry, _ := item.(map[string]any)
		if stringAt(entry, "relativePath") == want {
			return true
		}
	}
	return false
}
func listedCodex(response map[string]any, want string) (map[string]any, bool) {
	items, _ := object(response, "listCodexes")["codexes"].([]any)
	for _, item := range items {
		codex, _ := item.(map[string]any)
		if stringAt(codex, "codexId") == want {
			return codex, true
		}
	}
	return nil, false
}
func sessionCandidateForCWD(response map[string]any, want string) (map[string]any, bool) {
	items, _ := object(response, "listSessionCandidates")["sessions"].([]any)
	for _, item := range items {
		candidate, _ := item.(map[string]any)
		if filepath.Clean(stringAt(candidate, "cwd")) == filepath.Clean(want) {
			return candidate, true
		}
	}
	return nil, false
}
func stringAt(v map[string]any, keys ...string) string {
	x := object(v, keys[:len(keys)-1]...)[keys[len(keys)-1]]
	switch n := x.(type) {
	case string:
		return n
	case json.Number:
		return n.String()
	case float64:
		return fmt.Sprintf("%.0f", n)
	}
	return ""
}
func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
func mustWrite(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}
func mustJSON(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	mustWrite(t, path, append(data, '\n'))
}
func makeZIP(t *testing.T, path string) {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(file)
	w, err := z.Create("nested/note.txt")
	if err == nil {
		_, err = w.Write([]byte("zip entry"))
	}
	closeErr := z.Close()
	fileErr := file.Close()
	if err != nil {
		t.Fatal(err)
	}
	if closeErr != nil {
		t.Fatal(closeErr)
	}
	if fileErr != nil {
		t.Fatal(fileErr)
	}
}

func readZIPEntry(path, want string) ([]byte, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if entry.Name != want {
			continue
		}
		reader, err := entry.Open()
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(reader)
		closeErr := reader.Close()
		if readErr != nil {
			return nil, readErr
		}
		return data, closeErr
	}
	return nil, fmt.Errorf("ZIP entry %q not found", want)
}
