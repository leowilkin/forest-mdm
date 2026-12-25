package android

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/jwt"
	"google.golang.org/api/androidmanagement/v1"
	"google.golang.org/api/googleapi"
	"google.golang.org/api/option"

	"forestmdm/internal/app"
	"forestmdm/internal/op"
)

const googleTokenURL = "https://oauth2.googleapis.com/token"

// tokenTimeout bounds one request for an access token unless
// Options.TokenTimeout says otherwise.
const tokenTimeout = 20 * time.Second

// serviceAccountKey is the part of a Google Cloud service account key file
// Forest needs.
type serviceAccountKey struct {
	Type         string `json:"type"`
	ProjectID    string `json:"project_id"`
	PrivateKeyID string `json:"private_key_id"`
	PrivateKey   string `json:"private_key"`
	ClientEmail  string `json:"client_email"`
}

func parseKey(raw string) (*serviceAccountKey, error) {
	var k serviceAccountKey
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &k); err != nil {
		return nil, op.Invalid("key", "this is not a JSON file. Upload the key file exactly as Google Cloud downloaded it")
	}
	if k.Type != "service_account" {
		return nil, op.Invalid("key", "this is not a service account key (its type is %q). In Google Cloud, open the service account, then Keys, Add key, Create new key, JSON", k.Type)
	}
	if k.ProjectID == "" || k.ClientEmail == "" || !strings.Contains(k.PrivateKey, "PRIVATE KEY") {
		return nil, op.Invalid("key", "the key file is incomplete: project_id, client_email and private_key are required")
	}
	return &k, nil
}

// client is an authenticated Android Management API client for one project.
type client struct {
	svc        *androidmanagement.Service
	http       *http.Client // authenticated; used for the raw policy patch
	base       string       // API base URL with a trailing slash
	project    string
	account    string
	enterprise string // enterprises/LC..., empty until bound
}

// buildClient makes a client from a key file. The token endpoint is never
// taken from the file: an uploaded key must not be able to point the server
// at an arbitrary address.
func (c *Channel) buildClient(k *serviceAccountKey) (*client, error) {
	base := c.opt.HTTPClient
	if base == nil {
		base = http.DefaultClient
	}
	tokenURL := c.opt.TokenURL
	if tokenURL == "" {
		tokenURL = googleTokenURL
	}
	conf := &jwt.Config{Email: k.ClientEmail, PrivateKey: []byte(k.PrivateKey), PrivateKeyID: k.PrivateKeyID,
		Scopes: []string{androidmanagement.AndroidmanagementScope}, TokenURL: tokenURL}
	// The token source fetches access tokens with the client it is given here,
	// not with the client built from it below, so that one needs a timeout of
	// its own: without it a token endpoint that stops answering would hold a
	// request, and the lease with it, for as long as it liked. The source
	// outlives any one request, so it must not hang off a request context.
	limit := c.opt.TokenTimeout
	if limit <= 0 {
		limit = tokenTimeout
	}
	tokenClient := *base
	if tokenClient.Timeout == 0 || tokenClient.Timeout > limit {
		tokenClient.Timeout = limit
	}
	hc := conf.Client(context.WithValue(context.Background(), oauth2.HTTPClient, &tokenClient))
	hc.Timeout = 30 * time.Second
	opts := []option.ClientOption{option.WithHTTPClient(hc), option.WithUserAgent("forest-mdm/" + app.Version)}
	if c.opt.Endpoint != "" {
		opts = append(opts, option.WithEndpoint(c.opt.Endpoint))
	}
	svc, err := androidmanagement.NewService(context.Background(), opts...)
	if err != nil {
		return nil, err
	}
	b := svc.BasePath
	if !strings.HasSuffix(b, "/") {
		b += "/"
	}
	return &client{svc: svc, http: hc, base: b, project: k.ProjectID, account: k.ClientEmail}, nil
}

// client returns the API client for the stored key. It is rebuilt whenever the
// key changes; between changes the same client (and its access token) is reused.
func (c *Channel) client(ctx context.Context) (*client, error) {
	raw := c.a.Setting(ctx, setKey)
	if raw == "" {
		return nil, op.Unavailable("Android is not set up yet: upload a Google Cloud service account key in the Android setup guide")
	}
	memo := app.HashSecret(raw + "|" + c.opt.Endpoint + "|" + c.opt.TokenURL)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cl == nil || c.clKey != memo {
		k, err := parseKey(raw)
		if err != nil {
			return nil, err
		}
		cl, err := c.buildClient(k)
		if err != nil {
			return nil, err
		}
		c.cl, c.clKey = cl, memo
	}
	cl := *c.cl
	cl.enterprise = c.a.Setting(ctx, setEnterprise)
	return &cl, nil
}

// bound is client for work that needs an enterprise.
func (c *Channel) bound(ctx context.Context) (*client, error) {
	cl, err := c.client(ctx)
	if err != nil {
		return nil, err
	}
	if cl.enterprise == "" {
		return nil, op.Unavailable("Android is not set up yet: connect an Android Enterprise in the Android setup guide")
	}
	return cl, nil
}

func (cl *client) deviceName(externalID string) string {
	return cl.enterprise + "/devices/" + externalID
}

// patchPolicy writes a policy as raw JSON and returns Google's version number
// for it. The typed client is not used here on purpose: a policy may carry
// fields from custom.android_policy that are newer than the client library,
// and explicit false values, both of which the typed struct would drop.
func (cl *client) patchPolicy(ctx context.Context, name string, body []byte) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPatch, cl.base+"v1/"+name, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.http.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if err := googleapi.CheckResponse(resp); err != nil {
		return 0, err
	}
	var out struct {
		Version json.Number `json:"version"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return 0, err
	}
	v, _ := out.Version.Int64()
	return v, nil
}

func isNotFound(err error) bool {
	var ge *googleapi.Error
	return errors.As(err, &ge) && ge.Code == http.StatusNotFound
}

// explain turns an API failure into something an administrator can act on.
func explain(err error, project string) *op.Error {
	if err == nil {
		return nil
	}
	var oe *op.Error
	if errors.As(err, &oe) {
		return oe
	}
	var re *oauth2.RetrieveError
	if errors.As(err, &re) {
		return op.Errorf(409, "google_key_rejected", "Google did not accept the service account key. The key may have been deleted in Google Cloud: create a new JSON key for the service account and upload it.")
	}
	var ge *googleapi.Error
	if errors.As(err, &ge) {
		msg := ge.Message
		low := strings.ToLower(msg + " " + ge.Body)
		switch {
		case ge.Code == 403 && (strings.Contains(low, "service_disabled") || strings.Contains(low, "has not been used in project") || strings.Contains(low, "is disabled")):
			return op.Errorf(409, "google_api_disabled", "The Android Management API is not enabled for the Google Cloud project %s. Enable it, wait a minute and try again.", project)
		case ge.Code == 403:
			return op.Errorf(409, "google_permission", "Google refused the request: the service account needs the Android Management User role on the project %s. (%s)", project, msg)
		case ge.Code == 401:
			return op.Errorf(409, "google_key_rejected", "Google did not accept the service account key. Create a new JSON key for the service account and upload it.")
		case ge.Code == 404:
			return op.Errorf(404, "google_not_found", "Google does not know this any more: %s", msg)
		case ge.Code == 429:
			return op.Errorf(429, "google_quota", "Google is limiting requests for this project right now. Try again in a minute. (%s)", msg)
		}
		return op.Errorf(409, "google_error", "Google returned an error: %s", firstNonEmpty(msg, fmt.Sprintf("HTTP %d", ge.Code)))
	}
	return op.Errorf(409, "google_unreachable", "Could not reach Google's Android Management API from this server: %v", err)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
