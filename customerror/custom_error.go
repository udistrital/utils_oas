package customerror

import (
	"github.com/beego/beego/v2/core/logs"
	beego "github.com/beego/beego/v2/server/web"
	"github.com/udistrital/utils_oas/v2/auditoria"
	"github.com/udistrital/utils_oas/v2/xray"
)

type CustomErrorController struct {
	beego.Controller
}

func genericError(c *CustomErrorController, status string) {
	outputError := map[string]interface{}{"Success": false, "Status": status, "Message": c.Data["message"], "Data": c.Data["data"]}
	c.Data["json"] = outputError
	xray.EndSegment(c.Ctx)
	auditoria.LogRequest(c.Ctx)

	if err := c.ServeJSON(); err != nil {
		logs.Error("error al serializar la respuesta de error: %v", err)
	}
}

func (c *CustomErrorController) Error400() {
	genericError(c, "400")
}

func (c *CustomErrorController) Error401() {
	genericError(c, "401")
}

func (c *CustomErrorController) Error404() {
	genericError(c, "404")
}

func (c *CustomErrorController) Error405() {
	genericError(c, "405")
}

func (c *CustomErrorController) Error409() {
	genericError(c, "409")
}

func (c *CustomErrorController) Error500() {
	genericError(c, "500")
}

func (c *CustomErrorController) Error501() {
	genericError(c, "501")
}

func (c *CustomErrorController) Error502() {
	genericError(c, "502")
}

func (c *CustomErrorController) Error509() {
	genericError(c, "509")
}
