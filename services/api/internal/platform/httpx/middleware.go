package httpx

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/sylux/hermes/services/api/internal/platform/logx"
)

func RequestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader("X-Request-Id")
		if id == "" {
			id = uuid.NewString()
		}
		c.Set("request_id", id)
		c.Header("X-Request-Id", id)
		c.Request = c.Request.WithContext(logx.WithRequestID(c.Request.Context(), id))
		c.Next()
	}
}

func SecurityHeaders() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("X-Frame-Options", "DENY")
		c.Header("Referrer-Policy", "strict-origin-when-cross-origin")
		c.Header("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
		c.Header("Cross-Origin-Opener-Policy", "same-origin")
		// A API só devolve dados: nenhuma resposta pode carregar recurso nem ser emoldurada.
		c.Header("Content-Security-Policy", "default-src 'none'; frame-ancestors 'none'")
		// Ignorado pelo navegador em HTTP puro (desenvolvimento); vale atrás do TLS da borda.
		c.Header("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		c.Next()
	}
}

func Logger(base *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		logger := logx.From(c.Request.Context(), base)
		attrs := []any{
			slog.String("method", c.Request.Method),
			slog.String("path", c.FullPath()),
			slog.Int("status", c.Writer.Status()),
			slog.Int64("duration_ms", time.Since(start).Milliseconds()),
			slog.String("ip", c.ClientIP()),
		}
		if len(c.Errors) > 0 {
			attrs = append(attrs, slog.String("erro", c.Errors.Last().Error()))
		}
		switch {
		case c.Writer.Status() >= 500:
			logger.Error("requisição falhou", attrs...)
		case c.Writer.Status() >= 400:
			logger.Warn("requisição rejeitada", attrs...)
		default:
			logger.Info("requisição concluída", attrs...)
		}
	}
}

func Recovery(base *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				logx.From(c.Request.Context(), base).Error("panic capturado",
					slog.Any("panic", recovered),
					slog.String("path", c.FullPath()))
				Internal(c)
			}
		}()
		c.Next()
	}
}
