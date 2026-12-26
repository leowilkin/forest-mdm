package agentd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"forestmdm/internal/agentd/wire"
)

// serverError is an answer from the server that is not a success.
type serverError struct {
	Status  int
	Code    string
	Message string
}

func (e *serverError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("the server answered %d: %s", e.Status, e.Message)
	}
	return fmt.Sprintf("the server answered %d", e.Status)
}

// isUnenrolled reports whether err is the server saying this agent's
// credentials are no longer valid. A bare 401 from something in between (a
// proxy asking for a password) does not count.
func isUnenrolled(err error) bool {
	var se *serverError
	return errors.As(err, &se) && se.Status == http.StatusUnauthorized && se.Code == wire.ErrorUnenrolled
}

func isAlreadyEnrolled(err error) bool {
	var se *serverError
	return errors.As(err, &se) && se.Status == http.StatusConflict && se.Code == wire.ErrorAlreadyEnrolled
}

type client struct {
	base      string
	installID string
	secret    string
	http      *http.Client
}

func newClient(base, installID, secret string) *client {
	return &client{base: strings.TrimRight(base, "/"), installID: installID, secret: secret, http: &http.Client{}}
}

// normalizeServerURL checks and tidies the address given to install.
func normalizeServerURL(raw string) (string, error) {
	raw = strings.TrimRight(strings.TrimSpace(raw), "/")
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return "", fmt.Errorf("%q is not a server address; it should look like https://forest.example.test", raw)
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return "", fmt.Errorf("the server address must not contain a query, a fragment or a password")
	}
	return raw, nil
}

func (c *client) do(ctx context.Context, timeout time.Duration, method, path string, auth bool, in, out any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent())
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if auth {
		req.Header.Set("Authorization", "Bearer "+c.secret)
		req.Header.Set(wire.HeaderInstall, c.installID)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, wire.MaxResponseRead))
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusOK {
		se := &serverError{Status: resp.StatusCode}
		var er wire.ErrorResponse
		if json.Unmarshal(raw, &er) == nil {
			se.Code, se.Message = er.Error, er.Message
		}
		return se
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("the server sent an answer the agent cannot read (is %s a Forest server?)", c.base)
	}
	return nil
}

func (c *client) enroll(ctx context.Context, req wire.EnrollRequest) (*wire.EnrollResponse, error) {
	var resp wire.EnrollResponse
	if err := c.do(ctx, 30*time.Second, http.MethodPost, wire.PathEnroll, false, req, &resp); err != nil {
		return nil, err
	}
	if resp.Secret == "" || resp.DeviceID == "" {
		return nil, errors.New("the server accepted the enrollment but sent no credentials")
	}
	return &resp, nil
}

// checkin sends one check-in. wait is how long the server may hold it open.
func (c *client) checkin(ctx context.Context, req wire.CheckinRequest) (*wire.CheckinResponse, error) {
	var resp wire.CheckinResponse
	timeout := time.Duration(req.WaitSeconds)*time.Second + 30*time.Second
	if err := c.do(ctx, timeout, http.MethodPost, wire.PathCheckin, true, req, &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

// status asks whether the stored credentials are still valid, without
// claiming any work.
func (c *client) status(ctx context.Context) error {
	return c.do(ctx, 20*time.Second, http.MethodGet, wire.PathStatus, true, nil, &wire.StatusResponse{})
}

// leave tells the server the agent is being removed from this computer.
func (c *client) leave(ctx context.Context) error {
	return c.do(ctx, 15*time.Second, http.MethodPost, wire.PathLeave, true, struct{}{}, nil)
}
