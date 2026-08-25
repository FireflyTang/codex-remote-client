package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

var jsonMarshal = protojson.MarshalOptions{UseProtoNames: false}

func writeProtoJSON(w io.Writer, message proto.Message) error {
	data, err := jsonMarshal.Marshal(message)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", data)
	return err
}

func writeEnvelope(w io.Writer, kind string, field string, message proto.Message) error {
	data, err := jsonMarshal.Marshal(message)
	if err != nil {
		return err
	}
	envelope := struct {
		Kind  string          `json:"kind"`
		Name  string          `json:"-"`
		Value json.RawMessage `json:"-"`
	}{Kind: kind, Name: field, Value: data}
	base, err := json.Marshal(map[string]any{"kind": envelope.Kind, envelope.Name: envelope.Value})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "%s\n", base)
	return err
}

func renderResponse(w io.Writer, response *remotev1.Response) {
	switch body := response.Result.(type) {
	case *remotev1.Response_GetHost:
		h := body.GetHost.GetHost()
		fmt.Fprintf(w, "Host %s (%s): %s\n", h.GetName(), h.GetHostId(), shortEnum(h.GetStatus().String()))
		if runtime := h.GetRuntime(); runtime != nil {
			fmt.Fprintf(w, "Runtime: %s  Codex %s  restarts %d\n", shortEnum(runtime.GetStatus().String()), runtime.GetCodexVersion(), runtime.GetRestartCount())
		}
		fmt.Fprintf(w, "Capabilities: %s\n", strings.Join(body.GetHost.GetCapabilities().GetFeatureIds(), ", "))
	case *remotev1.Response_ListDirectories:
		for _, entry := range body.ListDirectories.GetDirectories() {
			fmt.Fprintf(w, "%s\t%s\n", entry.GetName(), entry.GetPath())
		}
	case *remotev1.Response_ListSessionCandidates:
		for _, s := range body.ListSessionCandidates.GetSessions() {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", s.GetSessionId(), shortEnum(s.GetAvailability().String()), s.GetCwd(), s.GetTitle())
		}
	case *remotev1.Response_ListCodexes:
		for _, c := range body.ListCodexes.GetCodexes() {
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", c.GetCodexId(), shortEnum(c.GetStatus().String()), c.GetCwd(), c.GetTitle())
		}
	case *remotev1.Response_CreateCodex:
		fmt.Fprintf(w, "Created %s (%s), directory-created=%t deduplicated=%t\n", body.CreateCodex.GetCodex().GetCodexId(), body.CreateCodex.GetCodex().GetCwd(), body.CreateCodex.GetDirectoryCreated(), body.CreateCodex.GetDeduplicated())
	case *remotev1.Response_ImportSession:
		fmt.Fprintf(w, "Imported %s, already-managed=%t history-complete=%t deduplicated=%t\n", body.ImportSession.GetCodex().GetCodexId(), body.ImportSession.GetAlreadyManaged(), body.ImportSession.GetHistoryComplete(), body.ImportSession.GetDeduplicated())
	case *remotev1.Response_WatchCodex:
		fmt.Fprintf(w, "Watching %s: %s at event %d", body.WatchCodex.GetCodexId(), shortEnum(body.WatchCodex.GetMode().String()), body.WatchCodex.GetHeadEventSeq())
		if body.WatchCodex.GetResetView() != nil {
			fmt.Fprintf(w, " (current: %s)", shortEnum(body.WatchCodex.GetResetView().GetCodex().GetStatus().String()))
		}
		fmt.Fprintln(w)
	case *remotev1.Response_UnwatchCodex:
		fmt.Fprintf(w, "Stopped watching %s\n", body.UnwatchCodex.GetCodexId())
	case *remotev1.Response_ListHistory:
		h := body.ListHistory.GetHistory()
		for _, turn := range h.GetTurns() {
			fmt.Fprintf(w, "%s\t%s\t%d items\n", turn.GetTurnId(), shortEnum(turn.GetStatus().String()), len(turn.GetItems()))
			for _, item := range turn.GetItems() {
				fmt.Fprintf(w, "  %s\n", itemSummary(item))
			}
		}
		if !h.GetHistoryComplete() {
			fmt.Fprintln(w, "[history is incomplete]")
		}
	case *remotev1.Response_StartTurn:
		fmt.Fprintf(w, "Turn started: %s (deduplicated=%t)\n", body.StartTurn.GetTurnId(), body.StartTurn.GetDeduplicated())
	case *remotev1.Response_InterruptTurn:
		fmt.Fprintf(w, "Turn interrupted: %s (deduplicated=%t)\n", body.InterruptTurn.GetTurnId(), body.InterruptTurn.GetDeduplicated())
	case *remotev1.Response_RespondApproval:
		fmt.Fprintf(w, "Approval %s: %s (deduplicated=%t)\n", body.RespondApproval.GetApproval().GetApprovalId(), shortEnum(body.RespondApproval.GetApproval().GetStatus().String()), body.RespondApproval.GetDeduplicated())
	case *remotev1.Response_RespondUserInput:
		fmt.Fprintf(w, "User input %s resolved=%t (deduplicated=%t)\n", body.RespondUserInput.GetRequest().GetUserInputRequestId(), body.RespondUserInput.GetRequest().GetResolved(), body.RespondUserInput.GetDeduplicated())
	case *remotev1.Response_UnmanageCodex:
		fmt.Fprintf(w, "Unmanaged %s (deduplicated=%t)\n", body.UnmanageCodex.GetCodex().GetCodexId(), body.UnmanageCodex.GetDeduplicated())
	case *remotev1.Response_RenameCodex:
		fmt.Fprintf(w, "Renamed %s to %q (deduplicated=%t)\n", body.RenameCodex.GetCodex().GetCodexId(), body.RenameCodex.GetCodex().GetTitle(), body.RenameCodex.GetDeduplicated())
	case *remotev1.Response_ForgetCodex:
		fmt.Fprintf(w, "Forgot %s (deduplicated=%t)\n", body.ForgetCodex.GetCodexId(), body.ForgetCodex.GetDeduplicated())
	case *remotev1.Response_GetWorkspace:
		state := body.GetWorkspace.GetAccessState()
		fmt.Fprintf(w, "Workspace %s: %s (%d active agents, generation %d, quiescence token %q)\n", body.GetWorkspace.GetWorkspaceRoot(), shortEnum(state.GetMutationStatus().String()), state.GetActiveAgentCount(), state.GetGeneration(), state.GetQuiescenceToken())
	case *remotev1.Response_ListWorkspaceEntries:
		for _, entry := range body.ListWorkspaceEntries.GetEntries() {
			fmt.Fprintf(w, "%s\t%s\t%d\t%s\n", shortEnum(entry.GetKind().String()), entry.GetRelativePath(), entry.GetSizeBytes(), workspaceRevision(entry.GetRevision()))
		}
	case *remotev1.Response_ReadWorkspaceTextFile:
		entry := body.ReadWorkspaceTextFile.GetEntry()
		fmt.Fprintf(w, "File %s (%s, %d bytes, revision %s, viewable=%t editable=%t)\n", entry.GetRelativePath(), shortEnum(entry.GetKind().String()), entry.GetSizeBytes(), workspaceRevision(entry.GetRevision()), entry.GetTextViewable(), entry.GetTextEditable())
		fmt.Fprint(w, body.ReadWorkspaceTextFile.GetUtf8Text())
	case *remotev1.Response_WriteWorkspaceTextFile:
		fmt.Fprintf(w, "Wrote %s (deduplicated=%t)\n", body.WriteWorkspaceTextFile.GetEntry().GetRelativePath(), body.WriteWorkspaceTextFile.GetDeduplicated())
	case *remotev1.Response_UploadWorkspaceEntry:
		fmt.Fprintf(w, "Uploaded %s (deduplicated=%t)\n", body.UploadWorkspaceEntry.GetEntry().GetRelativePath(), body.UploadWorkspaceEntry.GetDeduplicated())
	case *remotev1.Response_DownloadWorkspaceEntry:
		fmt.Fprintf(w, "Downloaded %s (%d bytes; use --output-file to save)\n", body.DownloadWorkspaceEntry.GetFilename(), len(body.DownloadWorkspaceEntry.GetContent()))
	default:
		fmt.Fprintf(w, "Response %s\n", response.GetRequestId())
	}
}

func renderEvent(w io.Writer, event *remotev1.Event) {
	prefix := fmt.Sprintf("[%s #%d]", event.GetCodexId(), event.GetEventSeq())
	switch body := event.Event.(type) {
	case *remotev1.Event_CodexUpdated:
		fmt.Fprintf(w, "%s codex %s\n", prefix, shortEnum(body.CodexUpdated.GetCodex().GetStatus().String()))
	case *remotev1.Event_CodexForgotten:
		fmt.Fprintf(w, "%s codex forgotten\n", prefix)
	case *remotev1.Event_TurnUpdated:
		fmt.Fprintf(w, "%s turn %s %s\n", prefix, body.TurnUpdated.GetTurnId(), shortEnum(body.TurnUpdated.GetStatus().String()))
	case *remotev1.Event_ItemStarted:
		fmt.Fprintf(w, "%s started %s\n", prefix, itemSummary(body.ItemStarted.GetItem()))
	case *remotev1.Event_ItemDelta:
		if command := body.ItemDelta.GetCommandOutput(); command != nil {
			fmt.Fprintf(w, "%s %s: %s", prefix, shortEnum(command.GetStream().String()), command.GetText())
			if !strings.HasSuffix(command.GetText(), "\n") {
				fmt.Fprintln(w)
			}
		} else {
			fmt.Fprintf(w, "%s %s", prefix, body.ItemDelta.GetText())
			if !strings.HasSuffix(body.ItemDelta.GetText(), "\n") {
				fmt.Fprintln(w)
			}
		}
	case *remotev1.Event_ItemUpdated:
		fmt.Fprintf(w, "%s updated %s\n", prefix, itemSummary(body.ItemUpdated.GetItem()))
	case *remotev1.Event_ItemCompleted:
		fmt.Fprintf(w, "%s completed %s\n", prefix, itemSummary(body.ItemCompleted.GetItem()))
	case *remotev1.Event_PendingRequestUpdated:
		pending := body.PendingRequestUpdated.GetRequest()
		if approval := pending.GetApproval(); approval != nil {
			fmt.Fprintf(w, "%s APPROVAL %s: %s [%s]\n  %s\n", prefix, approval.GetApprovalId(), approval.GetTitle(), shortEnum(approval.GetStatus().String()), approval.GetExplanation())
			if approval.GetStatus() == remotev1.ApprovalStatus_APPROVAL_STATUS_PENDING {
				decisions := make([]string, 0, len(approval.GetAllowedDecisions()))
				for _, decision := range approval.GetAllowedDecisions() {
					if decision != remotev1.ApprovalDecision_APPROVAL_DECISION_UNSPECIFIED {
						decisions = append(decisions, shortEnum(decision.String()))
					}
				}
				for _, decision := range decisions {
					fmt.Fprintf(w, "  reply: approve %s %s %s\n", event.GetCodexId(), approval.GetApprovalId(), decision)
				}
			}
		} else if input := pending.GetUserInput(); input != nil {
			state := "pending"
			if input.GetResolved() {
				state = "resolved"
			}
			fmt.Fprintf(w, "%s USER INPUT %s [%s]\n", prefix, input.GetUserInputRequestId(), state)
			for _, q := range input.GetQuestions() {
				fmt.Fprintf(w, "  %s: %s\n", q.GetQuestionId(), q.GetPrompt())
				for _, option := range q.GetOptions() {
					fmt.Fprintf(w, "    %s = %s (%s)\n", option.GetOptionId(), option.GetLabel(), option.GetDescription())
				}
			}
			if !input.GetResolved() {
				fmt.Fprintf(w, "  reply: answer %s %s question=value ...\n", event.GetCodexId(), input.GetUserInputRequestId())
			}
		}
	case *remotev1.Event_WarningRaised:
		fmt.Fprintf(w, "%s WARNING: %s\n", prefix, body.WarningRaised.GetWarning().GetMessage())
	case *remotev1.Event_WorkspaceAccessStateUpdated:
		state := body.WorkspaceAccessStateUpdated.GetAccessState()
		fmt.Fprintf(w, "%s workspace %s (%d active agents, generation %d)\n", prefix, shortEnum(state.GetMutationStatus().String()), state.GetActiveAgentCount(), state.GetGeneration())
	}
}

func itemSummary(item *remotev1.Item) string {
	if item == nil {
		return "<nil item>"
	}
	switch c := item.Content.(type) {
	case *remotev1.Item_AgentMessage:
		return "agent: " + c.AgentMessage.GetText()
	case *remotev1.Item_UserMessage:
		return fmt.Sprintf("user message (%d part(s))", len(c.UserMessage.GetInput()))
	case *remotev1.Item_ReasoningSummary:
		return "reasoning: " + c.ReasoningSummary.GetText()
	case *remotev1.Item_Plan:
		return fmt.Sprintf("plan (%d step(s))", len(c.Plan.GetSteps()))
	case *remotev1.Item_Command:
		return "command: " + strings.Join(c.Command.GetArgv(), " ")
	case *remotev1.Item_Tool:
		return "tool " + c.Tool.GetToolName() + ": " + c.Tool.GetSummary()
	case *remotev1.Item_FileChange:
		return fmt.Sprintf("file changes (%d)", len(c.FileChange.GetChanges()))
	default:
		return item.GetItemId() + " " + shortEnum(item.GetStatus().String())
	}
}

func shortEnum(value string) string {
	prefixes := []string{
		"HOST_STATUS_", "RUNTIME_STATUS_", "CODEX_STATUS_", "TURN_STATUS_", "ITEM_STATUS_",
		"APPROVAL_STATUS_", "APPROVAL_DECISION_", "SESSION_AVAILABILITY_", "OUTPUT_STREAM_",
		"WARNING_CODE_", "ERROR_CODE_", "WATCH_MODE_", "WATCH_RESET_REASON_", "MANAGEMENT_STATE_", "WORKSPACE_MUTATION_STATUS_", "WORKSPACE_ENTRY_KIND_",
	}
	for _, prefix := range prefixes {
		if strings.HasPrefix(value, prefix) {
			value = strings.TrimPrefix(value, prefix)
			break
		}
	}
	return strings.ToLower(strings.ReplaceAll(value, "_", "-"))
}

func workspaceRevision(revision string) string {
	if revision == "" {
		return "<none>"
	}
	return revision
}
