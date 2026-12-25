package storage

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	bucketService   = "s3"
	bucketAlgorithm = "AWS4-HMAC-SHA256"
	emptyPayload    = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"
)

const (
	URLStylePath        = "path"
	URLStyleVirtualHost = "virtual-host"
)

type BucketConfig struct {
	Endpoint        string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
	Region          string
	Prefix          string
	URLStyle        string
	HTTPClient      *http.Client
	Now             func() time.Time
}

type BucketStore struct {
	endpoint   *url.URL
	urlStyle   string
	bucket     string
	accessKey  string
	secretKey  string
	region     string
	prefix     string
	maxSize    int64
	httpClient *http.Client
	now        func() time.Time
}

var prefixPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)

func NewBucket(cfg BucketConfig, maxSize int64) (*BucketStore, error) {
	if strings.TrimSpace(cfg.Endpoint) == "" {
		return nil, errors.New("BUCKET_ENDPOINT não definido")
	}
	if strings.TrimSpace(cfg.Bucket) == "" {
		return nil, errors.New("BUCKET_NAME não definido")
	}
	if strings.TrimSpace(cfg.AccessKeyID) == "" || strings.TrimSpace(cfg.SecretAccessKey) == "" {
		return nil, errors.New("BUCKET_ACCESS_KEY_ID e BUCKET_SECRET_ACCESS_KEY são obrigatórios")
	}
	if !prefixPattern.MatchString(cfg.Prefix) {
		return nil, fmt.Errorf("prefixo %q inválido: use letras minúsculas, dígitos, hífen e sublinhado", cfg.Prefix)
	}
	if maxSize <= 0 {
		return nil, errors.New("tamanho máximo do armazenamento deve ser positivo")
	}
	raw := strings.TrimSpace(cfg.Endpoint)
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("BUCKET_ENDPOINT inválido: %w", err)
	}
	if parsed.Host == "" {
		return nil, errors.New("BUCKET_ENDPOINT inválido: host ausente")
	}
	region := strings.TrimSpace(cfg.Region)
	if region == "" {
		region = "auto"
	}
	style := strings.ToLower(strings.TrimSpace(cfg.URLStyle))
	switch style {
	case "":
		style = URLStylePath
	case URLStylePath, URLStyleVirtualHost:
	default:
		return nil, fmt.Errorf("estilo de URL %q inválido: use path ou virtual-host", cfg.URLStyle)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Minute}
	}
	clock := cfg.Now
	if clock == nil {
		clock = time.Now
	}
	return &BucketStore{
		endpoint:   parsed,
		urlStyle:   style,
		bucket:     strings.TrimSpace(cfg.Bucket),
		accessKey:  strings.TrimSpace(cfg.AccessKeyID),
		secretKey:  strings.TrimSpace(cfg.SecretAccessKey),
		region:     region,
		prefix:     cfg.Prefix,
		maxSize:    maxSize,
		httpClient: client,
		now:        clock,
	}, nil
}

func (s *BucketStore) Root() string {
	if s.urlStyle == URLStyleVirtualHost {
		return s.endpoint.Scheme + "://" + s.bucket + "." + s.endpoint.Host + "/" + s.prefix
	}
	return strings.TrimSuffix(s.endpoint.String(), "/") + "/" + s.bucket + "/" + s.prefix
}

func (s *BucketStore) objectTarget(key string) (url.URL, error) {
	sum, err := parseKey(key)
	if err != nil {
		return url.URL{}, err
	}
	object := s.prefix + "/" + keyPrefix + "/" + sum[0:2] + "/" + sum[2:4] + "/" + sum
	target := *s.endpoint
	if s.urlStyle == URLStyleVirtualHost {
		target.Host = s.bucket + "." + s.endpoint.Host
		target.Path = "/" + object
		return target, nil
	}
	target.Path = "/" + s.bucket + "/" + object
	return target, nil
}

func (s *BucketStore) Put(ctx context.Context, r io.Reader) (key string, sha256Hex string, size int64, err error) {
	if r == nil {
		return "", "", 0, errors.New("leitor de conteúdo ausente")
	}
	if err := ctx.Err(); err != nil {
		return "", "", 0, err
	}
	content, err := readLimited(ctx, r, s.maxSize)
	if err != nil {
		return "", "", 0, err
	}
	if len(content) == 0 {
		return "", "", 0, errors.New("conteúdo vazio não é gravável")
	}
	sum := sha256.Sum256(content)
	sha256Hex = hex.EncodeToString(sum[:])
	key, err = KeyFor(sha256Hex)
	if err != nil {
		return "", "", 0, err
	}
	size = int64(len(content))

	existing, err := s.Stat(ctx, key)
	switch {
	case err == nil && existing == size:
		return key, sha256Hex, size, nil
	case err == nil && existing != size:
		return "", "", 0, fmt.Errorf("%w: objeto existente tem %d bytes e o conteúdo recebido tem %d",
			ErrCorrupted, existing, size)
	case !errors.Is(err, ErrNotFound):
		return "", "", 0, err
	}

	payloadHash := hex.EncodeToString(sum[:])
	response, err := s.do(ctx, http.MethodPut, key, bytes.NewReader(content), payloadHash,
		map[string]string{"content-length": strconv.FormatInt(size, 10)})
	if err != nil {
		return "", "", 0, err
	}
	defer drain(response)
	if response.StatusCode != http.StatusOK {
		return "", "", 0, s.statusError("gravação", response)
	}
	return key, sha256Hex, size, nil
}

func (s *BucketStore) Open(ctx context.Context, key string) (io.ReadSeekCloser, error) {
	content, err := s.read(ctx, key)
	if err != nil {
		return nil, err
	}
	return nopReadSeekCloser{bytes.NewReader(content)}, nil
}

func (s *BucketStore) Stat(ctx context.Context, key string) (int64, error) {
	response, err := s.do(ctx, http.MethodHead, key, nil, emptyPayload, nil)
	if err != nil {
		return 0, err
	}
	defer drain(response)
	switch response.StatusCode {
	case http.StatusOK:
		size, err := strconv.ParseInt(response.Header.Get("Content-Length"), 10, 64)
		if err != nil {
			return 0, fmt.Errorf("tamanho devolvido pelo bucket é ilegível: %w", err)
		}
		return size, nil
	case http.StatusNotFound:
		return 0, ErrNotFound
	default:
		return 0, s.statusError("leitura de metadados", response)
	}
}

func (s *BucketStore) Verify(ctx context.Context, key string) error {
	_, err := s.read(ctx, key)
	return err
}

func (s *BucketStore) Delete(ctx context.Context, key string) error {
	if _, err := s.Stat(ctx, key); err != nil {
		return err
	}
	response, err := s.do(ctx, http.MethodDelete, key, nil, emptyPayload, nil)
	if err != nil {
		return err
	}
	defer drain(response)
	switch response.StatusCode {
	case http.StatusNoContent, http.StatusOK:
		return nil
	case http.StatusNotFound:
		return ErrNotFound
	default:
		return s.statusError("remoção", response)
	}
}

func (s *BucketStore) read(ctx context.Context, key string) ([]byte, error) {
	sum, err := parseKey(key)
	if err != nil {
		return nil, err
	}
	response, err := s.do(ctx, http.MethodGet, key, nil, emptyPayload, nil)
	if err != nil {
		return nil, err
	}
	defer drain(response)
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, ErrNotFound
	default:
		return nil, s.statusError("leitura", response)
	}
	content, err := readLimited(ctx, response.Body, s.maxSize)
	if err != nil {
		return nil, err
	}
	actual := sha256.Sum256(content)
	if hex.EncodeToString(actual[:]) != sum {
		return nil, ErrCorrupted
	}
	return content, nil
}

func (s *BucketStore) do(ctx context.Context, method, key string, body io.Reader, payloadHash string,
	extraHeaders map[string]string) (*http.Response, error) {
	target, err := s.objectTarget(key)
	if err != nil {
		return nil, err
	}
	request, err := http.NewRequestWithContext(ctx, method, target.String(), body)
	if err != nil {
		return nil, fmt.Errorf("montagem da requisição ao bucket falhou: %w", err)
	}
	for name, value := range extraHeaders {
		request.Header.Set(name, value)
		if strings.EqualFold(name, "content-length") {
			parsed, convErr := strconv.ParseInt(value, 10, 64)
			if convErr == nil {
				request.ContentLength = parsed
			}
		}
	}
	s.sign(request, payloadHash)
	response, err := s.httpClient.Do(request)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, fmt.Errorf("bucket indisponível: %w", err)
	}
	return response, nil
}

func (s *BucketStore) sign(request *http.Request, payloadHash string) {
	now := s.now().UTC()
	amzDate := now.Format("20060102T150405Z")
	dateStamp := now.Format("20060102")

	request.Header.Set("Host", request.URL.Host)
	request.Header.Set("X-Amz-Date", amzDate)
	request.Header.Set("X-Amz-Content-Sha256", payloadHash)

	signedNames := []string{"host", "x-amz-content-sha256", "x-amz-date"}
	canonicalHeaders := "host:" + request.URL.Host + "\n" +
		"x-amz-content-sha256:" + payloadHash + "\n" +
		"x-amz-date:" + amzDate + "\n"
	if length := request.Header.Get("content-length"); length != "" {
		signedNames = append([]string{"content-length"}, signedNames...)
		canonicalHeaders = "content-length:" + length + "\n" + canonicalHeaders
	}
	signedHeaders := strings.Join(signedNames, ";")

	canonicalRequest := strings.Join([]string{
		request.Method,
		canonicalURI(request.URL.Path),
		request.URL.RawQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")

	scope := strings.Join([]string{dateStamp, s.region, bucketService, "aws4_request"}, "/")
	hashed := sha256.Sum256([]byte(canonicalRequest))
	stringToSign := strings.Join([]string{
		bucketAlgorithm,
		amzDate,
		scope,
		hex.EncodeToString(hashed[:]),
	}, "\n")

	signingKey := hmacSHA256([]byte("AWS4"+s.secretKey), dateStamp)
	signingKey = hmacSHA256(signingKey, s.region)
	signingKey = hmacSHA256(signingKey, bucketService)
	signingKey = hmacSHA256(signingKey, "aws4_request")
	signature := hex.EncodeToString(hmacSHA256(signingKey, stringToSign))

	request.Header.Set("Authorization", fmt.Sprintf("%s Credential=%s/%s, SignedHeaders=%s, Signature=%s",
		bucketAlgorithm, s.accessKey, scope, signedHeaders, signature))
}

func canonicalURI(path string) string {
	if path == "" {
		return "/"
	}
	segments := strings.Split(path, "/")
	for i, segment := range segments {
		segments[i] = uriEncode(segment)
	}
	return strings.Join(segments, "/")
}

func uriEncode(segment string) string {
	const unreserved = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_.~"
	var out strings.Builder
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if strings.IndexByte(unreserved, c) >= 0 {
			out.WriteByte(c)
			continue
		}
		out.WriteString(fmt.Sprintf("%%%02X", c))
	}
	return out.String()
}

func hmacSHA256(key []byte, data string) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(data))
	return mac.Sum(nil)
}

func (s *BucketStore) statusError(action string, response *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(response.Body, 4<<10))
	detail := strings.TrimSpace(string(body))
	if code := extractXML(detail, "Code"); code != "" {
		detail = code
		if message := extractXML(string(body), "Message"); message != "" {
			detail += ": " + message
		}
	}
	if detail == "" {
		detail = "sem corpo"
	}
	if response.StatusCode == http.StatusForbidden || response.StatusCode == http.StatusUnauthorized {
		return fmt.Errorf("%s no bucket recusada (HTTP %d): credencial do bucket inválida ou sem permissão (%s)",
			action, response.StatusCode, detail)
	}
	return fmt.Errorf("%s no bucket falhou (HTTP %d): %s", action, response.StatusCode, detail)
}

func extractXML(body, tag string) string {
	abertura := "<" + tag + ">"
	fechamento := "</" + tag + ">"
	inicio := strings.Index(body, abertura)
	if inicio < 0 {
		return ""
	}
	fim := strings.Index(body[inicio:], fechamento)
	if fim < 0 {
		return ""
	}
	return body[inicio+len(abertura) : inicio+fim]
}

func drain(response *http.Response) {
	if response == nil || response.Body == nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 64<<10))
	_ = response.Body.Close()
}

type nopReadSeekCloser struct {
	*bytes.Reader
}

func (nopReadSeekCloser) Close() error { return nil }

func readLimited(ctx context.Context, r io.Reader, maxSize int64) ([]byte, error) {
	var buf bytes.Buffer
	chunk := make([]byte, copyBufSize)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		n, rerr := r.Read(chunk)
		if n > 0 {
			if int64(buf.Len()+n) > maxSize {
				return nil, ErrTooLarge
			}
			buf.Write(chunk[:n])
		}
		if rerr == io.EOF {
			return buf.Bytes(), nil
		}
		if rerr != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			return nil, fmt.Errorf("leitura do conteúdo falhou: %w", rerr)
		}
	}
}
