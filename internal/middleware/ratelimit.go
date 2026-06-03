package middleware

import (
	"net/http"
	"sync"

	"go-im-demo/internal/logger"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"
)

type IPRateLimiter struct {
	ips   map[string]*rate.Limiter
	mu    sync.RWMutex
	rate  rate.Limit
	burst int
}

func NewIPRateLimiter(r rate.Limit, b int) *IPRateLimiter {
	return &IPRateLimiter{
		ips:   make(map[string]*rate.Limiter),
		rate:  r,
		burst: b,
	}
}

func (i *IPRateLimiter) getLimiter(ip string) *rate.Limiter {
	i.mu.RLock()
	limiter, exists := i.ips[ip]
	i.mu.RUnlock()

	if exists {
		return limiter
	}

	i.mu.Lock()
	defer i.mu.Unlock()
	// double check
	if limiter, exists = i.ips[ip]; exists {
		return limiter
	}
	limiter = rate.NewLimiter(i.rate, i.burst)
	i.ips[ip] = limiter
	return limiter
}

// GlobalRateLimit 全局限流
func GlobalRateLimit(rps, burst int) gin.HandlerFunc {
	limiter := rate.NewLimiter(rate.Limit(rps), burst)
	return func(c *gin.Context) {
		if !limiter.Allow() {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "请求过于频繁，请稍后重试",
			})
			logger.L.Warnw("全局限流触发", "ip", c.ClientIP())
			return
		}
		c.Next()
	}
}

// PerIPRateLimit 单IP限流
func PerIPRateLimit(rps, burst int) gin.HandlerFunc {
	limiter := NewIPRateLimiter(rate.Limit(rps), burst)
	return func(c *gin.Context) {
		ip := c.ClientIP()
		if !limiter.getLimiter(ip).Allow() {
			c.AbortWithStatusJSON(http.StatusTooManyRequests, gin.H{
				"error": "请求过于频繁，请稍后重试",
			})
			logger.L.Warnw("IP限流触发", "ip", ip)
			return
		}
		c.Next()
	}
}

// LoginRateLimit 登录接口独立限流（防暴力破解）
func LoginRateLimit(rps int) gin.HandlerFunc {
	return PerIPRateLimit(rps, rps)
}

// RegisterRateLimit 注册接口独立限流
func RegisterRateLimit(rps int) gin.HandlerFunc {
	return PerIPRateLimit(rps, rps)
}
