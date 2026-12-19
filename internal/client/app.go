package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
)

// AppRequest is a Request from the Flutter window, with what the steps around the service
// need.
type AppRequest struct {
	Request
	Code  string       `json:"code,omitempty"`  // opens a shared server
	Host  string       `json:"host,omitempty"`  // completes an old-style token
	Plain bool         `json:"plain,omitempty"` // share the token itself
	Login *ServerLogin `json:"login,omitempty"`
}

// AppResponse adds a server locked for another device.
type AppResponse struct {
	Response
	Share    string `json:"share,omitempty"`
	Passcode string `json:"passcode,omitempty"`
}

// setUp handles the requests about a new server, which need no service. It sends a line per
// step and then the outcome.
func (req AppRequest) setUp(out *json.Encoder) bool {
	switch {
	case req.Cmd == "server-check" && req.Login != nil:
		_ = out.Encode(CheckServer(context.Background(), *req.Login))
	case req.Cmd == "server-setup" && req.Login != nil:
		_ = out.Encode(SetupServer(context.Background(), *req.Login, func(step SetupEvent) { _ = out.Encode(step) }))
	case req.Cmd == "server-update" && req.Login != nil:
		_ = out.Encode(UpdateServer(context.Background(), *req.Login, func(step SetupEvent) { _ = out.Encode(step) }))
	case req.Cmd == "server-restart" && req.Login != nil:
		_ = out.Encode(RestartServer(context.Background(), *req.Login, func(step SetupEvent) { _ = out.Encode(step) }))
	default:
		return false
	}
	return true
}

// answer does one request with the service behind call, whose failure it returns.
func (req AppRequest) answer(call func(Request) (Response, error)) (AppResponse, error) {
	fail := func(err error) (AppResponse, error) {
		st, callErr := call(Request{Cmd: "status"})
		return AppResponse{Response: Response{Error: err.Error(), Code: ErrorCode(err), Status: st.Status}}, callErr
	}
	if req.Cmd == "add" {
		name, token, err := readServer(req.Token, req.Code, req.Host)
		if err != nil {
			return fail(err)
		}
		if strings.TrimSpace(req.Name) == "" {
			req.Name = name
		}
		req.Token = token
	}
	r, err := call(req.Request)
	resp := AppResponse{Response: r}
	if err != nil || req.Cmd != "share" || !r.OK {
		return resp, err
	}
	resp.Share, resp.Text = resp.Text, ""
	if !req.Plain {
		name := ""
		for _, s := range resp.Status.Servers {
			if s.ID == req.ID {
				name = s.Name
			}
		}
		if resp.Share, resp.Passcode, err = SealShare(name, resp.Share); err != nil {
			return fail(err)
		}
	}
	return resp, nil
}

// AppAsk does one request of a window that runs as the user: JSON on in, JSON lines on out.
// Only what needs the service goes to it; logging in to a server keeps the user's rights.
func AppAsk(in io.Reader, out io.Writer) error {
	var req AppRequest
	if err := json.NewDecoder(io.LimitReader(in, maxRequest)).Decode(&req); err != nil {
		return errors.New("bad request")
	}
	enc := json.NewEncoder(out)
	if req.setUp(enc) {
		return nil
	}
	resp, err := req.answer(func(r Request) (Response, error) { return Call(SocketPath, r) })
	if err != nil && req.Cmd == "diag" {
		resp, err = AppResponse{Response: Response{Text: LocalReport(err)}}, nil
	}
	if err != nil {
		return err
	}
	return enc.Encode(resp)
}

// readServer understands everything a user may paste: a shared text with its code, an
// old token with the server's address, or a pairing token.
func readServer(text, code, host string) (name, token string, err error) {
	if IsShare(text) {
		return OpenShare(text, code)
	}
	if host != "" {
		token, err = UpgradeToken(context.Background(), text, host)
		return "", token, err
	}
	return "", text, nil
}
