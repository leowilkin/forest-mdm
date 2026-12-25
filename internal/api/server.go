// Package api serves the operation registry over HTTP: REST under /api/v1,
// the OpenAPI document, the MCP endpoint, channel device endpoints and the
// embedded web console.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"reflect"
	"strconv"
	"strings"
	"time"

	"forestmdm/internal/app"
	"forestmdm/internal/metrics"
	"forestmdm/internal/op"
	"forestmdm/internal/store"
	"forestmdm/internal/webui"
)

const (
	sessionCookie = "forest_session"
	// csrfHeader must be present on cookie-authenticated requests that change
	// state. Browsers do not let other sites set custom headers cross-origin.
	csrfHeader  = "X-Forest-Request"
	maxBodySize = 16 << 20
)

type Server struct {
	App      *app.App
	Registry *op.Registry
	Metrics  *metrics.Collector
	mux      *http.ServeMux
}

// New builds the server: core operations, then each channel's operations and routes.
func New(a *app.App) *Server {
	s := &Server{App: a, Registry: op.NewRegistry(), mux: http.NewServeMux()}
	s.Registry.Authorize = s.authorize
	s.registerSecurity()
	registerCore(s)
	for _, c := range a.Channels() {
		c.Operations(s.Registry)
		c.Routes(s.mux)
	}
	s.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok\n") })
	s.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if err := a.Store.Ping(r.Context()); err != nil {
			http.Error(w, "database unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok\n")
	})
	doc := s.openAPI()
	s.mux.HandleFunc("GET /api/v1/openapi.json", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, 200, doc) })
	for _, o := range s.Registry.All() {
		s.mux.Handle(o.Method+" /api/v1"+o.Path, s.restHandler(o))
	}
	s.mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, op.Errorf(404, "not_found", "no such endpoint: %s %s", r.Method, r.URL.Path))
	})
	// Devices download library apps here; the URL carries its own credential.
	s.mux.HandleFunc("GET /dl/apps/{version}/{token}/{file}", a.ServeAppDownload)
	s.mux.Handle("/mcp", s.mcpHandler())
	s.mux.Handle("/", webui.Handler())
	return s
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	rec := &statusRecorder{ResponseWriter: w, status: 200}
	rec.Header().Set("X-Content-Type-Options", "nosniff")
	rec.Header().Set("Referrer-Policy", "same-origin")
	rec.Header().Set("X-Frame-Options", "DENY")
	r = r.WithContext(op.WithActor(r.Context(), s.actor(r)))
	s.mux.ServeHTTP(rec, r)
	if s.Metrics != nil {
		s.Metrics.Observe(r.Pattern, rec.status, time.Since(start))
	}
	if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" {
		s.App.Log.Debug("http", "method", r.Method, "path", r.URL.Path, "status", rec.status, "ms", time.Since(start).Milliseconds())
	}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) { r.status = code; r.ResponseWriter.WriteHeader(code) }
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// ClientIP returns the caller's address, honouring X-Forwarded-For only when
// the server is configured to trust its proxy.
func ClientIP(r *http.Request, trustProxy bool) string {
	if trustProxy {
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			return strings.TrimSpace(parts[len(parts)-1])
		}
		if ip := r.Header.Get("X-Real-IP"); ip != "" {
			return ip
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// actor resolves who is calling from a bearer API token or the session cookie.
func (s *Server) actor(r *http.Request) *op.Actor {
	ip := ClientIP(r, s.App.Config.TrustProxy)
	var a *op.Actor
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		a = s.App.ActorForAPIToken(r.Context(), strings.TrimPrefix(h, "Bearer "))
	} else if c, err := r.Cookie(sessionCookie); err == nil {
		safe := r.Method == http.MethodGet || r.Method == http.MethodHead || r.Header.Get(csrfHeader) != ""
		if safe {
			a = s.App.ActorForSession(r.Context(), c.Value)
		}
	}
	if a == nil {
		a = &op.Actor{Type: "anonymous"}
	}
	a.IP = ip
	return a
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, token string) {
	c := &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteLaxMode,
		Secure: !s.App.Config.Dev && (r.TLS != nil || s.App.Config.TrustProxy || strings.HasPrefix(s.App.PublicURL(r.Context()), "https://"))}
	if token == "" {
		c.MaxAge = -1
	} else {
		c.MaxAge = int(app.SessionTTL.Seconds())
	}
	http.SetCookie(w, c)
}

// invoke runs an operation for REST and MCP alike and writes the audit entry
// for anything that changes state.
func (s *Server) invoke(ctx context.Context, o *op.Operation, decode func(in any) error) (any, error) {
	var input any
	out, err := o.Call(ctx, func(in any) error {
		input = in
		return decode(in)
	})
	if err != nil {
		var oe *op.Error
		if !errors.As(err, &oe) {
			if errors.Is(err, store.ErrNotFound) {
				return nil, op.NotFound(strings.TrimSuffix(o.Tag, "s"))
			}
			s.App.Log.Error("operation failed", "op", o.ID, "err", err)
			return nil, op.Errorf(500, "internal", "something went wrong on the server; the log has details")
		}
		return nil, err
	}
	if !o.ReadOnly() && !o.NoAudit {
		target := ""
		if input != nil {
			v := reflect.ValueOf(input).Elem()
			for _, p := range o.Params {
				if p.In == "path" {
					target = fmt.Sprint(v.FieldByIndex(p.Index).Interface())
					break
				}
			}
		}
		if target == "" && out != nil {
			if v := reflect.Indirect(reflect.ValueOf(out)); v.Kind() == reflect.Struct {
				if f := v.FieldByName("ID"); f.IsValid() && f.Kind() == reflect.String {
					target = f.String()
				}
			}
		}
		s.App.Audit(ctx, o.ID, strings.TrimSuffix(o.Tag, "s"), target, nil)
	}
	return out, nil
}

func (s *Server) restHandler(o *op.Operation) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := op.WithHTTP(r.Context(), &op.HTTP{W: w, R: r})
		if o.Upload != nil && op.ActorFrom(ctx).Role.Allows(o.Role) && o.Role != op.Public {
			// A large app takes longer to send than the server's read
			// timeout allows; only callers allowed to upload get more time.
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(2 * time.Hour))
		}
		out, err := s.invoke(ctx, o, func(in any) error { return bindREST(o, r, in) })
		if err != nil {
			writeError(w, err)
			return
		}
		switch v := out.(type) {
		case op.Empty:
			w.WriteHeader(http.StatusNoContent)
		case *op.File:
			w.Header().Set("Content-Type", v.ContentType)
			if v.Name != "" {
				w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", v.Name))
			}
			_, _ = w.Write(v.Data)
		default:
			writeJSON(w, http.StatusOK, out)
		}
	})
}

// bindREST fills the input struct from the JSON body, then the query string, then the path.
// An upload operation receives the raw body instead.
func bindREST(o *op.Operation, r *http.Request, in any) error {
	if o.Upload != nil && r.ContentLength != 0 {
		up := &op.Upload{Name: r.URL.Query().Get("filename"), ContentType: r.Header.Get("Content-Type"), Size: r.ContentLength, Body: r.Body}
		reflect.ValueOf(in).Elem().FieldByIndex(o.Upload).Set(reflect.ValueOf(up))
	}
	if o.HasBody {
		body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBodySize))
		if err != nil {
			return op.Errorf(413, "too_large", "request body is too large")
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			dec := json.NewDecoder(strings.NewReader(string(body)))
			dec.DisallowUnknownFields()
			if err := dec.Decode(in); err != nil {
				return op.BadRequest("invalid JSON body: %s", cleanJSONError(err))
			}
		}
	}
	v := reflect.ValueOf(in).Elem()
	for _, p := range o.Params {
		var raw string
		var present bool
		if p.In == "path" {
			raw, present = r.PathValue(p.Name), true
		} else {
			raw, present = r.URL.Query().Get(p.Name), r.URL.Query().Has(p.Name)
		}
		if !present {
			continue
		}
		if err := setField(v.FieldByIndex(p.Index), raw); err != nil {
			return op.Invalid(p.Name, "%v", err)
		}
	}
	return nil
}

func cleanJSONError(err error) string {
	return strings.TrimPrefix(err.Error(), "json: ")
}

func setField(f reflect.Value, raw string) error {
	if f.Kind() == reflect.Pointer {
		if raw == "" {
			return nil
		}
		f.Set(reflect.New(f.Type().Elem()))
		f = f.Elem()
	}
	switch f.Kind() {
	case reflect.String:
		f.SetString(raw)
	case reflect.Int, reflect.Int64:
		if raw == "" {
			return nil
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return errors.New("must be a whole number")
		}
		f.SetInt(n)
	case reflect.Bool:
		if raw == "" {
			return nil
		}
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("must be true or false")
		}
		f.SetBool(b)
	case reflect.Slice:
		if f.Type().Elem().Kind() != reflect.String {
			return errors.New("unsupported parameter type")
		}
		if raw == "" {
			return nil
		}
		parts := strings.Split(raw, ",")
		out := reflect.MakeSlice(f.Type(), len(parts), len(parts))
		for i, p := range parts {
			out.Index(i).SetString(strings.TrimSpace(p))
		}
		f.Set(out)
	default:
		return errors.New("unsupported parameter type")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeError renders the standard error envelope: {"error": {"code", "message", "fields"}}.
func writeError(w http.ResponseWriter, err error) {
	var oe *op.Error
	if !errors.As(err, &oe) {
		oe = op.Errorf(500, "internal", "something went wrong on the server")
	}
	writeJSON(w, oe.Status, map[string]any{"error": oe})
}
