package client

import (
	"context"
	"fmt"

	remotev1 "github.com/FireflyTang/codex-remote-protocol/gen/go/codex/remote/v1"
)

func (c *Client) GetHost(ctx context.Context, id string, in *remotev1.GetHostRequest) (*remotev1.GetHostResponse, error) {
	if in == nil {
		in = &remotev1.GetHostRequest{}
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_GetHost{GetHost: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetGetHost() == nil {
		return nil, responseMismatch("GetHost")
	}
	return r.GetGetHost(), nil
}

func (c *Client) ListDirectories(ctx context.Context, id string, in *remotev1.ListDirectoriesRequest) (*remotev1.ListDirectoriesResponse, error) {
	if in == nil {
		in = &remotev1.ListDirectoriesRequest{}
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ListDirectories{ListDirectories: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetListDirectories() == nil {
		return nil, responseMismatch("ListDirectories")
	}
	return r.GetListDirectories(), nil
}

func (c *Client) ListSessionCandidates(ctx context.Context, id string, in *remotev1.ListSessionCandidatesRequest) (*remotev1.ListSessionCandidatesResponse, error) {
	if in == nil {
		in = &remotev1.ListSessionCandidatesRequest{}
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ListSessionCandidates{ListSessionCandidates: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetListSessionCandidates() == nil {
		return nil, responseMismatch("ListSessionCandidates")
	}
	return r.GetListSessionCandidates(), nil
}

func (c *Client) ListCodexes(ctx context.Context, id string, in *remotev1.ListCodexesRequest) (*remotev1.ListCodexesResponse, error) {
	if in == nil {
		in = &remotev1.ListCodexesRequest{}
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ListCodexes{ListCodexes: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetListCodexes() == nil {
		return nil, responseMismatch("ListCodexes")
	}
	return r.GetListCodexes(), nil
}

func (c *Client) CreateCodex(ctx context.Context, id string, in *remotev1.CreateCodexRequest) (*remotev1.CreateCodexResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("CreateCodex")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_CreateCodex{CreateCodex: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetCreateCodex() == nil {
		return nil, responseMismatch("CreateCodex")
	}
	return r.GetCreateCodex(), nil
}

func (c *Client) ImportSession(ctx context.Context, id string, in *remotev1.ImportSessionRequest) (*remotev1.ImportSessionResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("ImportSession")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ImportSession{ImportSession: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetImportSession() == nil {
		return nil, responseMismatch("ImportSession")
	}
	return r.GetImportSession(), nil
}

func (c *Client) WatchCodex(ctx context.Context, id string, in *remotev1.WatchCodexRequest) (*remotev1.WatchCodexResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("WatchCodex")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_WatchCodex{WatchCodex: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetWatchCodex() == nil {
		return nil, responseMismatch("WatchCodex")
	}
	return r.GetWatchCodex(), nil
}

func (c *Client) UnwatchCodex(ctx context.Context, id string, in *remotev1.UnwatchCodexRequest) (*remotev1.UnwatchCodexResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("UnwatchCodex")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_UnwatchCodex{UnwatchCodex: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetUnwatchCodex() == nil {
		return nil, responseMismatch("UnwatchCodex")
	}
	return r.GetUnwatchCodex(), nil
}

func (c *Client) ListHistory(ctx context.Context, id string, in *remotev1.ListHistoryRequest) (*remotev1.ListHistoryResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("ListHistory")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ListHistory{ListHistory: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetListHistory() == nil {
		return nil, responseMismatch("ListHistory")
	}
	return r.GetListHistory(), nil
}

func (c *Client) StartTurn(ctx context.Context, id string, in *remotev1.StartTurnRequest) (*remotev1.StartTurnResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("StartTurn")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_StartTurn{StartTurn: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetStartTurn() == nil {
		return nil, responseMismatch("StartTurn")
	}
	return r.GetStartTurn(), nil
}

func (c *Client) InterruptTurn(ctx context.Context, id string, in *remotev1.InterruptTurnRequest) (*remotev1.InterruptTurnResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("InterruptTurn")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_InterruptTurn{InterruptTurn: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetInterruptTurn() == nil {
		return nil, responseMismatch("InterruptTurn")
	}
	return r.GetInterruptTurn(), nil
}

func (c *Client) RespondApproval(ctx context.Context, id string, in *remotev1.RespondApprovalRequest) (*remotev1.RespondApprovalResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("RespondApproval")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_RespondApproval{RespondApproval: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetRespondApproval() == nil {
		return nil, responseMismatch("RespondApproval")
	}
	return r.GetRespondApproval(), nil
}

func (c *Client) RespondUserInput(ctx context.Context, id string, in *remotev1.RespondUserInputRequest) (*remotev1.RespondUserInputResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("RespondUserInput")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_RespondUserInput{RespondUserInput: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetRespondUserInput() == nil {
		return nil, responseMismatch("RespondUserInput")
	}
	return r.GetRespondUserInput(), nil
}

func (c *Client) UnmanageCodex(ctx context.Context, id string, in *remotev1.UnmanageCodexRequest) (*remotev1.UnmanageCodexResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("UnmanageCodex")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_UnmanageCodex{UnmanageCodex: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetUnmanageCodex() == nil {
		return nil, responseMismatch("UnmanageCodex")
	}
	return r.GetUnmanageCodex(), nil
}

func (c *Client) RenameCodex(ctx context.Context, id string, in *remotev1.RenameCodexRequest) (*remotev1.RenameCodexResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("RenameCodex")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_RenameCodex{RenameCodex: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetRenameCodex() == nil {
		return nil, responseMismatch("RenameCodex")
	}
	return r.GetRenameCodex(), nil
}

func (c *Client) ForgetCodex(ctx context.Context, id string, in *remotev1.ForgetCodexRequest) (*remotev1.ForgetCodexResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("ForgetCodex")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ForgetCodex{ForgetCodex: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetForgetCodex() == nil {
		return nil, responseMismatch("ForgetCodex")
	}
	return r.GetForgetCodex(), nil
}

func (c *Client) GetWorkspace(ctx context.Context, id string, in *remotev1.GetWorkspaceRequest) (*remotev1.GetWorkspaceResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("GetWorkspace")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_GetWorkspace{GetWorkspace: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetGetWorkspace() == nil {
		return nil, responseMismatch("GetWorkspace")
	}
	return r.GetGetWorkspace(), nil
}

func (c *Client) ListWorkspaceEntries(ctx context.Context, id string, in *remotev1.ListWorkspaceEntriesRequest) (*remotev1.ListWorkspaceEntriesResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("ListWorkspaceEntries")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ListWorkspaceEntries{ListWorkspaceEntries: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetListWorkspaceEntries() == nil {
		return nil, responseMismatch("ListWorkspaceEntries")
	}
	return r.GetListWorkspaceEntries(), nil
}

func (c *Client) ReadWorkspaceTextFile(ctx context.Context, id string, in *remotev1.ReadWorkspaceTextFileRequest) (*remotev1.ReadWorkspaceTextFileResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("ReadWorkspaceTextFile")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_ReadWorkspaceTextFile{ReadWorkspaceTextFile: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetReadWorkspaceTextFile() == nil {
		return nil, responseMismatch("ReadWorkspaceTextFile")
	}
	return r.GetReadWorkspaceTextFile(), nil
}

func (c *Client) WriteWorkspaceTextFile(ctx context.Context, id string, in *remotev1.WriteWorkspaceTextFileRequest) (*remotev1.WriteWorkspaceTextFileResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("WriteWorkspaceTextFile")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_WriteWorkspaceTextFile{WriteWorkspaceTextFile: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetWriteWorkspaceTextFile() == nil {
		return nil, responseMismatch("WriteWorkspaceTextFile")
	}
	return r.GetWriteWorkspaceTextFile(), nil
}

func (c *Client) UploadWorkspaceEntry(ctx context.Context, id string, in *remotev1.UploadWorkspaceEntryRequest) (*remotev1.UploadWorkspaceEntryResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("UploadWorkspaceEntry")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_UploadWorkspaceEntry{UploadWorkspaceEntry: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetUploadWorkspaceEntry() == nil {
		return nil, responseMismatch("UploadWorkspaceEntry")
	}
	return r.GetUploadWorkspaceEntry(), nil
}

func (c *Client) DownloadWorkspaceEntry(ctx context.Context, id string, in *remotev1.DownloadWorkspaceEntryRequest) (*remotev1.DownloadWorkspaceEntryResponse, error) {
	if in == nil {
		return nil, errorsNilRequest("DownloadWorkspaceEntry")
	}
	r, err := c.Do(ctx, &remotev1.Request{RequestId: id, Request: &remotev1.Request_DownloadWorkspaceEntry{DownloadWorkspaceEntry: in}})
	if err != nil {
		return nil, err
	}
	if err = responseError(r); err != nil {
		return nil, err
	}
	if r.GetDownloadWorkspaceEntry() == nil {
		return nil, responseMismatch("DownloadWorkspaceEntry")
	}
	return r.GetDownloadWorkspaceEntry(), nil
}

func responseMismatch(operation string) error {
	return fmt.Errorf("%w: %s response payload mismatch", ErrProtocol, operation)
}

func errorsNilRequest(operation string) error {
	return fmt.Errorf("%s request is required", operation)
}
