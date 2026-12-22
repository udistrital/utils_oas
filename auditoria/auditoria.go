package auditoria

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/astaxie/beego"
	"github.com/astaxie/beego/cache"
	beegoCtx "github.com/astaxie/beego/context"
	"github.com/astaxie/beego/logs"
	"github.com/astaxie/beego/orm"
	"github.com/aws/aws-xray-sdk-go/v2/xray"
)

const (
	authorizationKey = "Authorization"
	userKey          = "user"
)

// userInfoURL es variable solo para poder apuntarla a un servidor de prueba en los tests.
var userInfoURL = "https://autenticacion.portaloas.udistrital.edu.co/oauth2/userinfo"

// usuarioKey es la clave del contexto con el Usuario completo. Es de un tipo propio para que no
// choque con claves de otros paquetes; se lee con UsuarioDe.
type usuarioKey struct{}

var appName = beego.AppConfig.String("appname")
var globalLogger = &customSQLLogger{}
var authHTTPClient = &http.Client{Timeout: 30 * time.Second}
var c cache.Cache

// Usuario es lo que responde el userinfo del servidor de autenticación para el token de la petición.
type Usuario struct {
	Documento          string `json:"documento"`
	DocumentoCompuesto string `json:"documento_compuesto"`
	Email              string `json:"email"`
	Role               string `json:"role"`
	Sub                string `json:"sub"`
}

// UsuarioDe devuelve el usuario que el middleware validó para la petición. ok es false si la
// petición no trajo token o el token no es válido.
func UsuarioDe(ctx context.Context) (Usuario, bool) {
	user, ok := ctx.Value(usuarioKey{}).(Usuario)
	return user, ok
}

type requestLog struct {
	AppName      string         `json:"app_name"`
	Agent        string         `json:"agent,omitempty"`
	Data         map[string]any `json:"data"`
	Date         string         `json:"date"`
	Host         string         `json:"host"`
	IPUser       string         `json:"ip_user"`
	Method       string         `json:"method"`
	Path         string         `json:"path"`
	Query        string         `json:"query,omitempty"`
	Schema       string         `json:"schema,omitempty"`
	SQLStatement string         `json:"sql_statement,omitempty"`
	Status       int            `json:"status"`
	TraceID      string         `json:"trace_id,omitempty"`
	User         string         `json:"user"`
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
// the orm.LogFunc hook can ever be request-scoped, and beego v1 has no ORM
// filter chain — there is no hook that sees both the query and the request.
//
// Fixing it means wrapping the database/sql driver with one implementing
// driver.QueryerContext and driver.ExecerContext, which receive both the query
// string and the context. That requires changes in the database package.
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
	beego.InsertFilter("/:version/*", beego.AfterExec, LogRequest, false)
}

func resolveUser(ctx *beegoCtx.Context, enforceAuth bool) {
	token := ctx.Request.Header.Get(authorizationKey)
	if token == "" {
		if enforceAuth && beego.BConfig.RunMode != beego.DEV {
			logs.Warn("missing access token")
			ctx.Input.SetData("message", "unauthorized")
			ctx.Abort(401, "401")
		}

		return
	}

	reqCtx := context.WithValue(ctx.Request.Context(), authorizationKey, token)

	if user, ok := c.Get(token).(Usuario); ok && user.Sub != "" {
		setUser(ctx, reqCtx, user)
		return
	}

	var user Usuario
	if status, err := getUserInfo(reqCtx, &user); err != nil {
		logs.Error("error al validar el token: %v, status %d", err, status)
		if enforceAuth {
			ctx.Input.SetData("message", "unauthorized")
			ctx.Abort(401, "401")
		}
		return
	}

	if err := c.Put(token, user, 60*time.Minute); err != nil {
		logs.Warn("error al guardar el token el cache:", err)
	}

	setUser(ctx, reqCtx, user)
}

// setUser deja en el contexto de la petición el sub en userKey, como antes (lo lee LogRequest y
// quien ya lo usaba), y el usuario completo, que se lee con UsuarioDe.
func setUser(ctx *beegoCtx.Context, reqCtx context.Context, user Usuario) {
	reqCtx = context.WithValue(reqCtx, userKey, user.Sub)
	reqCtx = context.WithValue(reqCtx, usuarioKey{}, user)
	ctx.Request = ctx.Request.WithContext(reqCtx)
}

func LogRequest(ctx *beegoCtx.Context) {
	user, _ := ctx.Request.Context().Value(userKey).(string)

	status := http.StatusOK

	if ctx.ResponseWriter.Status != 0 {
		status = ctx.ResponseWriter.Status
	} else if ctx.Output.Status != 0 {
		status = ctx.Output.Status
	}

	entry := requestLog{
		AppName:      appName,
		Agent:        ctx.Input.UserAgent(),
		Data:         sanitizeInputData(ctx.Input.Data()),
		Date:         time.Now().Format(time.RFC3339),
		Host:         ctx.Request.Host,
		IPUser:       ctx.Input.IP(),
		Method:       ctx.Request.Method,
		Path:         ctx.Request.URL.Path,
		Query:        ctx.Request.URL.RawQuery,
		Schema:       ctx.Input.Scheme(),
		SQLStatement: globalLogger.GetLastQuery(),
		Status:       status,
		TraceID:      xray.TraceID(ctx.Request.Context()),
		User:         user,
	}

	if jsonData, err := json.Marshal(entry); err != nil {
		logs.Error("error al serializar log a JSON:", err)
	} else {
		logs.Info(string(jsonData))
	}
}

func sanitizeInputData(input any) map[string]any {
	switch data := input.(type) {
	case map[string]any:
		return data
	case map[any]any:
		converted := make(map[string]any, len(data))
		for k, v := range data {
			converted[fmt.Sprintf("%v", k)] = v
		}
		return converted
	}
	return nil
}

func getUserInfo(ctx context.Context, target any) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userInfoURL, nil)
	if err != nil {
		return 0, fmt.Errorf("could not create request: %w", err)
	}

	req.Header.Set("Accept", "application/json")
	if token, ok := ctx.Value(authorizationKey).(string); ok && token != "" {
		req.Header.Set(authorizationKey, token)
	}

	resp, err := authHTTPClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < http.StatusOK || resp.StatusCode > http.StatusIMUsed {
		return resp.StatusCode, fmt.Errorf("unexpected status code: %d", resp.StatusCode)
	}

	if err := json.NewDecoder(resp.Body).Decode(target); err != nil {
		return resp.StatusCode, fmt.Errorf("response body could not be decoded into target: %w", err)
	}

	return resp.StatusCode, nil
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
