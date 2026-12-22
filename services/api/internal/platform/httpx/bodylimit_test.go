package httpx

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestBodyLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(BodyLimit(16, 64))
	router.POST("/x", func(c *gin.Context) {
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			c.String(http.StatusBadRequest, "cortado em %d", len(body))
			return
		}
		c.String(http.StatusOK, "%d", len(body))
	})

	send := func(size int, contentType string, chunked bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(strings.Repeat("a", size)))
		req.Header.Set("Content-Type", contentType)
		if chunked {
			req.ContentLength = -1
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	cases := []struct {
		name        string
		size        int
		contentType string
		chunked     bool
		status      int
	}{
		{"dentro do teto", 16, "application/json", false, http.StatusOK},
		{"acima do teto com Content-Length", 17, "application/json", false, http.StatusRequestEntityTooLarge},
		{"acima do teto em pedaços", 1000, "application/json", true, http.StatusBadRequest},
		{"multipart dentro do teto próprio", 64, "multipart/form-data; boundary=x", false, http.StatusOK},
		{"multipart acima do teto próprio", 65, "Multipart/Form-Data; boundary=x", false, http.StatusRequestEntityTooLarge},
		{"sem tipo de conteúdo usa o teto menor", 17, "", false, http.StatusRequestEntityTooLarge},
	}
	for _, tc := range cases {
		rec := send(tc.size, tc.contentType, tc.chunked)
		if rec.Code != tc.status {
			t.Errorf("%s: status %d, esperado %d (%s)", tc.name, rec.Code, tc.status, rec.Body.String())
		}
		if tc.chunked && !strings.Contains(rec.Body.String(), "cortado em 16") {
			t.Errorf("%s: a leitura não parou no teto: %s", tc.name, rec.Body.String())
		}
	}
}
