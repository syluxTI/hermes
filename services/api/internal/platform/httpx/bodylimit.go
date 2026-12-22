package httpx

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// BodyLimit limita o corpo de toda requisição: maxBody para qualquer conteúdo e maxMultipart para
// multipart/form-data (envio de arquivos, cujo handler ainda aplica o seu próprio teto, menor ou igual).
//
// Com Content-Length acima do teto a resposta é 413 antes de ler um byte. Sem Content-Length
// (corpo em pedaços) a leitura é cortada no teto e o handler recebe o erro de leitura — nunca o corpo inteiro.
func BodyLimit(maxBody, maxMultipart int64) gin.HandlerFunc {
	return func(c *gin.Context) {
		limit := maxBody
		if strings.HasPrefix(strings.ToLower(c.GetHeader("Content-Type")), "multipart/form-data") {
			limit = maxMultipart
		}
		if c.Request.ContentLength > limit {
			Fail(c, http.StatusRequestEntityTooLarge, "payload_too_large", "Requisição grande demais",
				"O corpo da requisição excede o tamanho permitido")
			return
		}
		if c.Request.Body != nil {
			c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, limit)
		}
		c.Next()
	}
}
