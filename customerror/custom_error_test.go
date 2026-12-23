package customerror

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	beego "github.com/beego/beego/v2/server/web"
)

type pruebaController struct {
	beego.Controller
}

func (c *pruebaController) Get() {
	c.Ctx.WriteString("ok")
}

func TestErroresDeRuta(t *testing.T) {
	beego.BConfig.WebConfig.AutoRender = false
	beego.Router("/prueba", &pruebaController{}, "get:Get")
	beego.ErrorController(&CustomErrorController{})

	for _, caso := range []struct {
		metodo, ruta string
		codigo       int
		status       string
	}{
		{http.MethodGet, "/no-existe", http.StatusNotFound, "404"},
		{"OTRO", "/prueba", http.StatusMethodNotAllowed, "405"},
	} {
		rec := httptest.NewRecorder()
		beego.BeeApp.Handlers.ServeHTTP(rec, httptest.NewRequest(caso.metodo, caso.ruta, nil))

		var r struct {
			Success *bool
			Status  string
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &r); err != nil {
			t.Fatalf("%s %s: la respuesta no es JSON: %v: %s", caso.metodo, caso.ruta, err, rec.Body.String())
		}
		if rec.Code != caso.codigo || r.Status != caso.status || r.Success == nil || *r.Success {
			t.Errorf("%s %s: llegó HTTP %d y %s", caso.metodo, caso.ruta, rec.Code, rec.Body.String())
		}
	}
}
