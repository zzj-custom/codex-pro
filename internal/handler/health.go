package handler

import (
	"net"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Health 仅检查本机工作进程，避免对端维护或网络故障导致网关被反复重启。
func (h Handler) Health(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !net.ParseIP(c.RemoteIP()).IsLoopback() {
		c.Status(http.StatusForbidden)
		return
	}
	if c.Request.URL.RawQuery != "" {
		c.Status(http.StatusBadRequest)
		return
	}
	if h.Shutdown != nil && h.Shutdown.Err() != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	c.Status(http.StatusOK)
}
