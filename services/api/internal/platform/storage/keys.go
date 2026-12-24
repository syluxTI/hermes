package storage

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

type Lister interface {
	Keys(ctx context.Context, fn func(key string, size int64) error) error
}

var ErrStopWalk = errors.New("enumeração interrompida pelo chamador")

func (s *Store) Keys(ctx context.Context, fn func(key string, size int64) error) error {
	raiz := filepath.Join(s.root, keyPrefix)
	info, err := os.Stat(raiz)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("leitura da raiz do armazenamento falhou: %w", err)
	}
	if !info.IsDir() {
		return fmt.Errorf("raiz do armazenamento %s não é diretório", raiz)
	}

	walkErr := filepath.WalkDir(raiz, func(caminho string, entrada fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entrada.IsDir() {
			return nil
		}
		relativo, err := filepath.Rel(raiz, caminho)
		if err != nil {
			return err
		}
		partes := strings.Split(filepath.ToSlash(relativo), "/")
		if len(partes) != 3 {
			return nil
		}
		sum := partes[2]
		if !isHexSum(sum) || partes[0] != sum[0:2] || partes[1] != sum[2:4] {
			return nil
		}
		dados, err := entrada.Info()
		if err != nil {
			return err
		}
		return fn(keyPrefix+"/"+partes[0]+"/"+partes[1]+"/"+sum, dados.Size())
	})
	if errors.Is(walkErr, ErrStopWalk) {
		return nil
	}
	return walkErr
}

type listBucketResult struct {
	XMLName               xml.Name `xml:"ListBucketResult"`
	IsTruncated           bool     `xml:"IsTruncated"`
	NextContinuationToken string   `xml:"NextContinuationToken"`
	Contents              []struct {
		Key  string `xml:"Key"`
		Size int64  `xml:"Size"`
	} `xml:"Contents"`
}

func (s *BucketStore) Keys(ctx context.Context, fn func(key string, size int64) error) error {
	prefixo := s.prefix + "/" + keyPrefix + "/"
	token := ""
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		pagina, err := s.listPage(ctx, prefixo, token)
		if err != nil {
			return err
		}
		for _, objeto := range pagina.Contents {
			chave, ok := s.keyFromObject(objeto.Key)
			if !ok {
				continue
			}
			if err := fn(chave, objeto.Size); err != nil {
				if errors.Is(err, ErrStopWalk) {
					return nil
				}
				return err
			}
		}
		if !pagina.IsTruncated || pagina.NextContinuationToken == "" {
			return nil
		}
		if pagina.NextContinuationToken == token {
			return errors.New("o bucket devolveu o mesmo cursor duas vezes: listagem interrompida para não girar sem fim")
		}
		token = pagina.NextContinuationToken
	}
}

func (s *BucketStore) keyFromObject(objeto string) (string, bool) {
	resto := strings.TrimPrefix(objeto, s.prefix+"/")
	if resto == objeto {
		return "", false
	}
	partes := strings.Split(resto, "/")
	if len(partes) != 4 || partes[0] != keyPrefix {
		return "", false
	}
	sum := partes[3]
	if !isHexSum(sum) || partes[1] != sum[0:2] || partes[2] != sum[2:4] {
		return "", false
	}
	return resto, true
}

func (s *BucketStore) listPage(ctx context.Context, prefixo, token string) (listBucketResult, error) {
	consulta := url.Values{}
	consulta.Set("list-type", "2")
	consulta.Set("prefix", prefixo)
	consulta.Set("max-keys", "1000")
	if token != "" {
		consulta.Set("continuation-token", token)
	}

	alvo := *s.endpoint
	if s.urlStyle == URLStyleVirtualHost {
		alvo.Host = s.bucket + "." + s.endpoint.Host
		alvo.Path = "/"
	} else {
		alvo.Path = "/" + s.bucket
	}
	alvo.RawQuery = consulta.Encode()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, alvo.String(), nil)
	if err != nil {
		return listBucketResult{}, fmt.Errorf("montagem da listagem falhou: %w", err)
	}
	s.sign(request, emptyPayload)

	response, err := s.httpClient.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return listBucketResult{}, ctxErr
		}
		return listBucketResult{}, fmt.Errorf("bucket indisponível: %w", err)
	}
	defer drain(response)
	if response.StatusCode != http.StatusOK {
		return listBucketResult{}, s.statusError("listagem", response)
	}

	corpo, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return listBucketResult{}, fmt.Errorf("leitura da listagem falhou: %w", err)
	}
	var pagina listBucketResult
	if err := xml.Unmarshal(corpo, &pagina); err != nil {
		return listBucketResult{}, fmt.Errorf("listagem do bucket ilegível: %w", err)
	}
	return pagina, nil
}

var (
	_ Lister = (*Store)(nil)
	_ Lister = (*BucketStore)(nil)
)
