package auditoria

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-xray-sdk-go/v2/xray"
	"github.com/beego/beego/v2/client/cache"
	"github.com/beego/beego/v2/client/orm"
	"github.com/beego/beego/v2/core/logs"
	beego "github.com/beego/beego/v2/server/web"
	beegoCtx "github.com/beego/beego/v2/server/web/context"
)

const (
	authorizationKey = "Authorization"
	startTimeKey     = "startTime"
	userKey          = "user"
	userInfoURL      = "https://autenticacion.portaloas.udistrital.edu.co/oauth2/userinfo"
	userCacheTTL     = 60 * time.Minute
)

var appName, _ = beego.AppConfig.String("appname")
var globalLogger = &customSQLLogger{}
var authHTTPClient = &http.Client{Timeout: 30 * time.Second}
var c cache.Cache

type Usuario struct {
	Documento          string `json:"documento"`
	DocumentoCompuesto string `json:"documento_compuesto"`
	Email              string `json:"email"`
	Role               string `json:"role"`
	Sub                string `json:"sub"`
}

func UserFromContext(ctx context.Context) (Usuario, bool) {
	user, ok := ctx.Value(userKey).(Usuario)
	return user, ok
}

type requestLog struct {
	AppName       string `json:"app_name"`
	Agent         string `json:"agent,omitempty"`
	Date          string `json:"date"`
	DurationNS    int64  `json:"duration_ns,omitempty"`
	Host          string `json:"host"`
	IPUser        string `json:"ip_user"`
	Method        string `json:"method"`
	Path          string `json:"path"`
	Query         string `json:"query,omitempty"`
	RemoteAddr    string `json:"remote_addr"`
	Route         string `json:"route,omitempty"`
	Schema        string `json:"schema,omitempty"`
	SQLStatement  string `json:"sql_statement,omitempty"`
	StatusCode    int    `json:"status_code"`
	TraceID       string `json:"trace_id,omitempty"`
	User          string `json:"user"`
	XForwardedFor string `json:"x_forwarded_for,omitempty"`
}

// customSQLLogger intercepts beego ORM debug output to capture the last executed
// SQL statement for audit logging.
//
// NOTE: the ORM logger is global — there is no way to associate a query with a
// specific request. As a result this implementation captures only the last
// query written globally. A mutex makes reads/writes race-safe, but under
// concurrent load the captured value may belong to a different request, so an
// audit entry can attribute another caller's query to this user.
//
// This cannot be fixed in place. beego's only source of SQL text is
// debugLogQueies, which takes no context.Context, so neither orm.DebugLog nor
// the orm.LogFunc hook can ever be request-scoped. orm.AddGlobalFilterChain
// does provide a context.Context, but its orm.Invocation exposes only Method,
// Args and GetTableName() — never the rendered SQL.
//
// Fixing it therefore means choosing what to record:
//   - Log operations instead of SQL: register an orm.FilterChain that appends
//     {Method, GetTableName(), duration} to a recorder held in the request
//     context. Correct per-request association; loses the literal statement.
//   - Keep the literal SQL: wrap the database/sql driver with one implementing
//     driver.QueryerContext and driver.ExecerContext, which receive both the
//     query string and the context. Requires changes in the database package.
//
// Either way, callers must use the ctx-aware ORM methods (ReadWithCtx,
// InsertWithCtx, AllWithCtx, CountWithCtx, ...) passing the request context;
// queries issued through the non-ctx methods are silently not recorded. Note
// that QueryTableWithCtx and QueryM2MWithCtx are deprecated no-ops for context
// — on a QuerySeter chain the context belongs on the terminal call.
type customSQLLogger struct {
	mu        sync.Mutex
	lastQuery string
}

func InitWithAuthEnforcer() {
	configureMiddleware(true)
}

func InitMiddleware() {
	configureMiddleware(false)
}

func configureMiddleware(enforceAuth bool) {
	var err error
	c, err = cache.NewCache("memory", `{"interval":300}`)
	if err != nil {
		logs.Error("error al inicializar el cache:", err)
		return
	}

	orm.DebugLog = orm.NewLog(globalLogger)
	logs.Info("middleware inicializado correctamente.")

	beego.InsertFilter("/:version/*", beego.BeforeExec, func(ctx *beegoCtx.Context) { resolveUser(ctx, enforceAuth) })
	beego.InsertFilter("/:version/*", beego.AfterExec, LogRequest, beego.WithReturnOnOutput(false))
}

func resolveUser(ctx *beegoCtx.Context, enforceAuth bool) {
	reqCtx := context.WithValue(ctx.Request.Context(), startTimeKey, time.Now())
	ctx.Request = ctx.Request.WithContext(reqCtx)

	token := ctx.Request.Header.Get(authorizationKey)
	if token == "" {
		if enforceAuth && beego.BConfig.RunMode != beego.DEV {
			logs.Warn("missing access token")
			ctx.Input.SetData("message", "unauthorized")
			ctx.Abort(401, "401")
		}

		return
	}

	reqCtx = context.WithValue(reqCtx, authorizationKey, token)
	cachedUser, err := c.Get(reqCtx, token)
	if err == nil {
		if user, ok := cachedUser.(Usuario); ok && user.Sub != "" {
			ctx.Request = ctx.Request.WithContext(context.WithValue(reqCtx, userKey, user))
			return
		}
	}

	if clientID, exp, err := appToken(reqCtx, token); !errors.Is(err, errNotAppToken) {
		if err != nil {
			logs.Error("token de aplicación inválido: %v", err)
			if enforceAuth {
				ctx.Input.SetData("message", "unauthorized")
				ctx.Abort(401, "401")
			}
			return
		}
		setUser(ctx, reqCtx, token, Usuario{Sub: appPrefix + clientID}, min(userCacheTTL, exp.Sub(now())))
		return
	}

	user, status, err := getUserInfo(reqCtx)
	if err != nil {
		logs.Error("error al validar el token: %v, status %d", err, status)
		if enforceAuth {
			ctx.Input.SetData("message", "unauthorized")
			ctx.Abort(401, "401")
		}
		return
	}

	user.Role = filterRoles(user.Role)
	setUser(ctx, reqCtx, token, user, userCacheTTL)
}

// setUser attaches the user to the request and caches it by token.
func setUser(ctx *beegoCtx.Context, reqCtx context.Context, token string, user Usuario, ttl time.Duration) {
	if ttl > 0 {
		if err := c.Put(reqCtx, token, user, ttl); err != nil {
			logs.Warn("error al guardar el token el cache:", err)
		}
	}

	ctx.Request = ctx.Request.WithContext(context.WithValue(reqCtx, userKey, user))
}

func LogRequest(ctx *beegoCtx.Context) {
	user, _ := UserFromContext(ctx.Request.Context())

	status := http.StatusOK

	if ctx.ResponseWriter.Status != 0 {
		status = ctx.ResponseWriter.Status
	} else if ctx.Output.Status != 0 {
		status = ctx.Output.Status
	}

	route, _ := ctx.Input.GetData("RouterPattern").(string)

	entry := requestLog{
		AppName:       appName,
		Agent:         ctx.Input.UserAgent(),
		Date:          time.Now().Format(time.RFC3339),
		DurationNS:    elapsedNS(ctx.Request.Context()),
		Host:          ctx.Request.Host,
		IPUser:        ctx.Input.IP(),
		Method:        ctx.Request.Method,
		Path:          ctx.Request.URL.Path,
		Query:         ctx.Request.URL.RawQuery,
		RemoteAddr:    ctx.Request.RemoteAddr,
		Route:         route,
		Schema:        ctx.Input.Scheme(),
		SQLStatement:  globalLogger.GetLastQuery(),
		StatusCode:    status,
		TraceID:       xray.TraceID(ctx.Request.Context()),
		User:          user.Sub,
		XForwardedFor: strings.Join(ctx.Request.Header.Values("X-Forwarded-For"), ", "),
	}

	if jsonData, err := json.Marshal(entry); err != nil {
		logs.Error("error al serializar log a JSON:", err)
	} else {
		logs.Info(string(jsonData))
	}
}

func elapsedNS(ctx context.Context) int64 {
	start, ok := ctx.Value(startTimeKey).(time.Time)
	if !ok {
		return 0
	}
	return time.Since(start).Nanoseconds()
}

func getUserInfo(ctx context.Context) (Usuario, int, error) {
	var user Usuario

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return user, 0, fmt.Errorf("could not create request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	if token, ok := ctx.Value(authorizationKey).(string); ok && token != "" {
		req.Header.Set(authorizationKey, token)
	}

	resp, err := authHTTPClient.Do(req)
	if err != nil {
		return user, 0, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return user, resp.StatusCode, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return user, resp.StatusCode, fmt.Errorf("response body could not be decoded: %w", err)
	}

	return user, resp.StatusCode, nil
}

// filterRoles drops internal and application roles, except Internal/everyone and
// Internal/selfsignup.
func filterRoles(roles string) string {
	var filtered []string
	for _, role := range strings.Split(roles, ",") {
		role = strings.TrimSpace(role)
		if role == "" {
			continue
		}
		if role == "Internal/everyone" || role == "Internal/selfsignup" || !isInternalOrApplicationRole(role) {
			filtered = append(filtered, role)
		}
	}
	return strings.Join(filtered, ",")
}

func isInternalOrApplicationRole(name string) bool {
	for _, prefix := range []string{"Internal/", "Application/"} {
		if len(name) >= len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}

func (l *customSQLLogger) Write(p []byte) (int, error) {
	logMessage := string(p)

	re := regexp.MustCompile(`\[(SELECT|INSERT|UPDATE|DELETE).*`)
	match := re.FindString(logMessage)

	l.mu.Lock()
	l.lastQuery = match
	l.mu.Unlock()

	return len(p), nil
}

func (l *customSQLLogger) GetLastQuery() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.TrimSpace(l.lastQuery)
}
