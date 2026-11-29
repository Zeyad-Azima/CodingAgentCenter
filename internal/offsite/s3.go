package offsite

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

// S3 talks to Amazon S3 or any S3-compatible service (Backblaze B2, Cloudflare
// R2, Wasabi, MinIO, ...) using Signature Version 4, implemented here with the
// standard library only.
type S3 struct {
	Endpoint  string // empty = AWS; otherwise e.g. https://s3.eu-central-003.backblazeb2.com
	Region    string
	Bucket    string
	Prefix    string // folder inside the bucket, e.g. "cac"
	AccessKey string
	SecretKey string
	Client    *http.Client
	now       func() time.Time
}

func (c *S3) Describe() string {
	host := "Amazon S3"
	if c.Endpoint != "" {
		if u, err := url.Parse(c.Endpoint); err == nil {
			host = u.Host
		}
	}
	d := "bucket " + c.Bucket
	if c.Prefix != "" {
		d += "/" + c.Prefix
	}
	return d + " on " + host
}

// Validate checks the settings before any request is made.
func (c *S3) Validate() error {
	if c.Bucket == "" || c.AccessKey == "" || c.SecretKey == "" {
		return errors.New("bucket, access key and secret key are required")
	}
	if strings.ContainsAny(c.Bucket, "/?#% ") {
		return errors.New("the bucket name can't contain / ? # % or spaces")
	}
	if c.Endpoint != "" {
		u, err := url.Parse(c.Endpoint)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
			return errors.New("the endpoint must look like https://s3.example.com")
		}
	}
	if c.Prefix != "" && checkName(c.Prefix) != nil {
		return errors.New("the folder inside the bucket may use lowercase letters, digits, - and /")
	}
	return nil
}

func (c *S3) region() string {
	if c.Region == "" {
		return "us-east-1"
	}
	return c.Region
}

func (c *S3) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 0, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func (c *S3) key(name string) string {
	if c.Prefix == "" {
		return name
	}
	return strings.Trim(c.Prefix, "/") + "/" + name
}

// objectURL builds the URL for a key ("" = the bucket itself).
// AWS uses virtual-hosted style; custom endpoints use path style, which every
// S3-compatible service supports.
func (c *S3) objectURL(key string, q url.Values) *url.URL {
	var u *url.URL
	if c.Endpoint == "" {
		u = &url.URL{Scheme: "https", Host: c.Bucket + ".s3." + c.region() + ".amazonaws.com", Path: "/" + key}
	} else {
		base, _ := url.Parse(strings.TrimRight(c.Endpoint, "/"))
		u = &url.URL{Scheme: base.Scheme, Host: base.Host, Path: "/" + c.Bucket}
		if key != "" {
			u.Path += "/" + key
		}
	}
	if q != nil {
		u.RawQuery = canonicalQuery(q)
	}
	return u
}

// uriEncode is SigV4's encoding: everything but A-Z a-z 0-9 - _ . ~ is
// percent-encoded; '/' is kept when encoding a path.
func uriEncode(s string, path bool) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.' || ch == '~' || (path && ch == '/') {
			b.WriteByte(ch)
		} else {
			fmt.Fprintf(&b, "%%%02X", ch)
		}
	}
	return b.String()
}

func canonicalQuery(q url.Values) string {
	keys := make([]string, 0, len(q))
	for k := range q {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var parts []string
	for _, k := range keys {
		vs := append([]string(nil), q[k]...)
		sort.Strings(vs)
		for _, v := range vs {
			parts = append(parts, uriEncode(k, false)+"="+uriEncode(v, false))
		}
	}
	return strings.Join(parts, "&")
}

func hmacSHA256(key []byte, s string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(s))
	return m.Sum(nil)
}

const emptySHA256 = "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"

// sign adds SigV4 headers to req. payloadHash is the hex SHA-256 of the body.
// Signed headers: host, every x-amz-* header, and content-type/range when set.
func (c *S3) sign(req *http.Request, payloadHash string) {
	t := time.Now().UTC()
	if c.now != nil {
		t = c.now().UTC()
	}
	amzDate := t.Format("20060102T150405Z")
	day := amzDate[:8]
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)

	host := req.Host
	if host == "" {
		host = req.URL.Host
	}
	hdrs := map[string]string{"host": host}
	for k, v := range req.Header {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "x-amz-") || lk == "content-type" || lk == "range" || lk == "content-md5" {
			hdrs[lk] = strings.Join(strings.Fields(strings.Join(v, ",")), " ")
		}
	}
	names := make([]string, 0, len(hdrs))
	for k := range hdrs {
		names = append(names, k)
	}
	sort.Strings(names)
	var canonHdrs strings.Builder
	for _, k := range names {
		canonHdrs.WriteString(k + ":" + hdrs[k] + "\n")
	}
	signed := strings.Join(names, ";")
	canonical := strings.Join([]string{
		req.Method,
		uriEncode(req.URL.Path, true),
		req.URL.RawQuery, // already canonical (see objectURL)
		canonHdrs.String(),
		signed,
		payloadHash,
	}, "\n")
	scope := day + "/" + c.region() + "/s3/aws4_request"
	sum := sha256.Sum256([]byte(canonical))
	toSign := "AWS4-HMAC-SHA256\n" + amzDate + "\n" + scope + "\n" + hex.EncodeToString(sum[:])
	k := hmacSHA256([]byte("AWS4"+c.SecretKey), day)
	k = hmacSHA256(k, c.region())
	k = hmacSHA256(k, "s3")
	k = hmacSHA256(k, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256(k, toSign))
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential="+c.AccessKey+"/"+scope+", SignedHeaders="+signed+", Signature="+sig)
}

type s3Error struct {
	Code    string `xml:"Code"`
	Message string `xml:"Message"`
}

func (c *S3) do(ctx context.Context, method, key string, q url.Values, body io.ReadSeeker, size int64, payloadHash string) (*http.Response, error) {
	u := c.objectURL(key, q)
	var rd io.Reader
	if body != nil {
		if _, err := body.Seek(0, io.SeekStart); err != nil {
			return nil, err
		}
		rd = body
	}
	req, err := http.NewRequestWithContext(ctx, method, u.String(), rd)
	if err != nil {
		return nil, err
	}
	req.URL = u // keep our exact encoding
	if body != nil {
		req.ContentLength = size
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	if payloadHash == "" {
		payloadHash = emptySHA256
	}
	c.sign(req, payloadHash)
	resp, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
		var e s3Error
		xml.Unmarshal(b, &e)
		if resp.StatusCode == 404 && (e.Code == "NoSuchKey" || e.Code == "" && method != "PUT") {
			return nil, ErrNotFound
		}
		return nil, friendlyS3(resp.StatusCode, e)
	}
	return resp, nil
}

func friendlyS3(status int, e s3Error) error {
	switch e.Code {
	case "NoSuchBucket":
		return errors.New("the bucket doesn't exist (check the name and the region)")
	case "InvalidAccessKeyId":
		return errors.New("the access key isn't recognized")
	case "SignatureDoesNotMatch":
		return errors.New("the secret key doesn't match the access key")
	case "AccessDenied":
		return errors.New("access denied: the key needs permission to list, read, write and delete in this bucket")
	case "AuthorizationHeaderMalformed", "IllegalLocationConstraintException", "PermanentRedirect":
		return fmt.Errorf("wrong region for this bucket (%s)", strings.TrimSpace(e.Message))
	}
	if status == 301 || status == 307 {
		return errors.New("the service redirected the request: check the region or the endpoint")
	}
	if e.Code != "" {
		return fmt.Errorf("storage service: %s (%s)", e.Code, strings.TrimSpace(e.Message))
	}
	return fmt.Errorf("storage service answered HTTP %d", status)
}

func (c *S3) Put(ctx context.Context, name string, r io.ReadSeeker, size int64, sha string) error {
	if err := checkName(name); err != nil {
		return err
	}
	resp, err := c.do(ctx, "PUT", c.key(name), nil, r, size, sha)
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

func (c *S3) Get(ctx context.Context, name string) (io.ReadCloser, error) {
	if err := checkName(name); err != nil {
		return nil, err
	}
	resp, err := c.do(ctx, "GET", c.key(name), nil, nil, 0, "")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

func (c *S3) Delete(ctx context.Context, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	resp, err := c.do(ctx, "DELETE", c.key(name), nil, nil, 0, "")
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	io.Copy(io.Discard, resp.Body)
	return resp.Body.Close()
}

type listResult struct {
	Contents []struct {
		Key  string `xml:"Key"`
		Size int64  `xml:"Size"`
	} `xml:"Contents"`
	IsTruncated           bool   `xml:"IsTruncated"`
	NextContinuationToken string `xml:"NextContinuationToken"`
}

func (c *S3) List(ctx context.Context, prefix string) ([]Object, error) {
	full := c.key(prefix)
	strip := len(c.key(""))
	var out []Object
	token := ""
	for page := 0; page < 100000; page++ {
		q := url.Values{"list-type": {"2"}, "prefix": {full}}
		if token != "" {
			q.Set("continuation-token", token)
		}
		resp, err := c.do(ctx, "GET", "", q, nil, 0, "")
		if errors.Is(err, ErrNotFound) {
			return nil, errors.New("the bucket doesn't exist (check the name and the region)")
		}
		if err != nil {
			return nil, err
		}
		var lr listResult
		err = xml.NewDecoder(io.LimitReader(resp.Body, 64<<20)).Decode(&lr)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("listing the bucket: %w", err)
		}
		for _, o := range lr.Contents {
			if len(o.Key) >= strip && strings.HasPrefix(o.Key, full) {
				out = append(out, Object{Name: o.Key[strip:], Size: o.Size})
			}
		}
		if !lr.IsTruncated || lr.NextContinuationToken == "" {
			break
		}
		token = lr.NextContinuationToken
	}
	return out, nil
}
