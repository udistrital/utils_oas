package auditoria

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/astaxie/beego/cache"
	beegoCtx "github.com/astaxie/beego/context"
)

func newBeegoContext(token string) *beegoCtx.Context {
	req := httptest.NewRequest(http.MethodGet, "/v1/recurso", nil)
	if token != "" {
		req.Header.Set(authorizationKey, token)
	}
	ctx := beegoCtx.NewContext()
	ctx.Reset(httptest.NewRecorder(), req)
	return ctx
}

// El middleware deja el usuario completo en el contexto y el sub en userKey, también cuando el
// token ya está en caché.
func TestResolveUserDejaElUsuarioCompleto(t *testing.T) {
	var queries atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries.Add(1)
		if r.Header.Get(authorizationKey) != "Bearer valido" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(`{"documento":"123","documento_compuesto":"CC123","sub":"uuid@carbon.super","role":"ASISTENTE_DEPENDENCIA,Internal/everyone","email":"usuario@udistrital.edu.co"}`))
	}))
	defer server.Close()

	previousURL := userInfoURL
	userInfoURL = server.URL
	defer func() { userInfoURL = previousURL }()
	var err error
	if c, err = cache.NewCache("memory", `{"interval":300}`); err != nil {
		t.Fatal(err)
	}

	expected := Usuario{
		Documento:          "123",
		DocumentoCompuesto: "CC123",
		Email:              "usuario@udistrital.edu.co",
		Role:               "ASISTENTE_DEPENDENCIA,Internal/everyone",
		Sub:                "uuid@carbon.super",
	}
	for i := 0; i < 2; i++ {
		ctx := newBeegoContext("Bearer valido")
		resolveUser(ctx, false)
		user, ok := UsuarioDe(ctx.Request.Context())
		if !ok || !reflect.DeepEqual(user, expected) {
			t.Fatalf("intento %d: usuario = %+v, ok = %v", i+1, user, ok)
		}
		if sub, _ := ctx.Request.Context().Value(userKey).(string); sub != expected.Sub {
			t.Fatalf("intento %d: userKey = %q, se esperaba el sub", i+1, sub)
		}
	}
	if n := queries.Load(); n != 1 {
		t.Fatalf("el segundo intento sale de la caché: %d consultas al userinfo", n)
	}

	for _, token := range []string{"", "Bearer invalido"} {
		ctx := newBeegoContext(token)
		resolveUser(ctx, false)
		if _, ok := UsuarioDe(ctx.Request.Context()); ok {
			t.Fatalf("token %q: no debe quedar usuario en el contexto", token)
		}
	}
}
