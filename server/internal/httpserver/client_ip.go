package httpserver

import (
	"net/netip"

	"github.com/gin-gonic/gin"
)

// requestClientIP 返回 gin 解析出的客户端 IP，IPv4 映射地址按 IPv4 显示。
// 双栈监听的反向代理（如 HAProxy bind ":::port v4v6"）会把 IPv4 客户端写成
// "::ffff:a.b.c.d" 放进 X-Forwarded-For。
func requestClientIP(c *gin.Context) string {
	ip := c.ClientIP()
	if addr, err := netip.ParseAddr(ip); err == nil {
		return addr.Unmap().String()
	}
	return ip
}
