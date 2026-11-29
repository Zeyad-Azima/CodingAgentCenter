package offsite

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

func testKeys(t *testing.T) *Keys {
	t.Helper()
	m := make([]byte, 32)
	rand.Read(m)
	k, err := KeysFromMaster(m)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestEncryptRoundTrip(t *testing.T) {
	k := testKeys(t)
	for _, n := range []int{0, 1, 100, chunkSize - 1, chunkSize, chunkSize + 1, 3 * chunkSize, 3*chunkSize + 7} {
		plain := make([]byte, n)
		rand.Read(plain)
		var enc bytes.Buffer
		if err := k.Encrypt(&enc, bytes.NewReader(plain), "blobs/x"); err != nil {
			t.Fatal(err)
		}
		if int64(enc.Len()) != EncryptedSize(int64(n)) {
			t.Fatalf("n=%d: size %d, EncryptedSize says %d", n, enc.Len(), EncryptedSize(int64(n)))
		}
		var dec bytes.Buffer
		if err := k.Decrypt(&dec, bytes.NewReader(enc.Bytes()), "blobs/x"); err != nil {
			t.Fatalf("n=%d: %v", n, err)
		}
		if !bytes.Equal(dec.Bytes(), plain) {
			t.Fatalf("n=%d: plaintext differs", n)
		}
	}
}

func TestDecryptRejectsTampering(t *testing.T) {
	k := testKeys(t)
	plain := make([]byte, 2*chunkSize+500)
	rand.Read(plain)
	var enc bytes.Buffer
	k.Encrypt(&enc, bytes.NewReader(plain), "blobs/a")
	ct := enc.Bytes()
	full := chunkSize + tagSize
	hdr := len(magic) + saltLen
	cases := map[string][]byte{
		"flipped bit":         func() []byte { b := bytes.Clone(ct); b[hdr+10] ^= 1; return b }(),
		"truncated mid-chunk": ct[:len(ct)-3],
		"dropped last chunk":  ct[:hdr+2*full],
		"dropped first chunk": append(bytes.Clone(ct[:hdr]), ct[hdr+full:]...),
		"swapped chunks":      append(append(bytes.Clone(ct[:hdr]), ct[hdr+full:hdr+2*full]...), append(bytes.Clone(ct[hdr:hdr+full]), ct[hdr+2*full:]...)...),
		"empty":               {},
		"header only":         ct[:hdr],
	}
	for name, b := range cases {
		if err := k.Decrypt(io.Discard, bytes.NewReader(b), "blobs/a"); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want ErrCorrupt", name, err)
		}
	}
	if err := k.Decrypt(io.Discard, bytes.NewReader(ct), "blobs/b"); !errors.Is(err, ErrCorrupt) {
		t.Error("an object must not decrypt under another name")
	}
	if err := testKeys(t).Decrypt(io.Discard, bytes.NewReader(ct), "blobs/a"); !errors.Is(err, ErrCorrupt) {
		t.Error("another key must not decrypt it")
	}
}

func TestHeaderUnlock(t *testing.T) {
	if _, _, err := NewHeader("short"); err == nil {
		t.Fatal("a short passphrase must be refused")
	}
	h, k, err := NewHeader("correct horse battery staple")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(h.Check+h.Salt, hex.EncodeToString(k.Master)) {
		t.Fatal("header leaks the key")
	}
	k2, err := h.Unlock("correct horse battery staple")
	if err != nil || !bytes.Equal(k2.Master, k.Master) {
		t.Fatalf("unlock: %v", err)
	}
	if _, err := h.Unlock("correct horse battery stapler"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("wrong passphrase: %v", err)
	}
	if !h.Matches(k) || h.Matches(testKeys(t)) {
		t.Fatal("Matches")
	}
	if k.BlobName("ab") == k2.BlobName("ac") || !strings.HasPrefix(k.BlobName("ab"), "blobs/") || strings.Contains(k.BlobName("ab"), "ab"+"\x00") {
		t.Fatal("BlobName")
	}
}

// Examples from the AWS S3 SigV4 documentation ("Signature Calculations for
// the Authorization Header: Transferring Payload in a Single Chunk").
func TestSigV4AWSExamples(t *testing.T) {
	c := &S3{Region: "us-east-1", AccessKey: "AKIAIOSFODNN7EXAMPLE", SecretKey: "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		now: func() time.Time { return time.Date(2013, 5, 24, 0, 0, 0, 0, time.UTC) }}

	get, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/test.txt", nil)
	get.Header.Set("Range", "bytes=0-9")
	c.sign(get, emptySHA256)
	want := "AWS4-HMAC-SHA256 Credential=AKIAIOSFODNN7EXAMPLE/20130524/us-east-1/s3/aws4_request, SignedHeaders=host;range;x-amz-content-sha256;x-amz-date, Signature=f0e8bdb87c964420e857bd35b5d6ed310bd44f0170aba48dd91039c6036bdb41"
	if got := get.Header.Get("Authorization"); got != want {
		t.Errorf("GET object:\n got %s\nwant %s", got, want)
	}

	list, _ := http.NewRequest("GET", "https://examplebucket.s3.amazonaws.com/", nil)
	list.URL.RawQuery = canonicalQuery(url.Values{"max-keys": {"2"}, "prefix": {"J"}})
	c.sign(list, emptySHA256)
	if got := list.Header.Get("Authorization"); !strings.HasSuffix(got, "Signature=34b48302e7b5fa45bde8084f4b7868a86f0a534bc59db6670ed5711ef69dc6f7") {
		t.Errorf("GET bucket (list): %s", got)
	}
}

// fakeS3 is a tiny in-memory S3 for exercising the client end to end. It
// checks that requests are signed with the right key and payload hash.
type fakeS3 struct {
	mu   sync.Mutex
	objs map[string][]byte
	page int
	t    *testing.T
}

func (f *fakeS3) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := r.Header.Get("Authorization")
	if !strings.Contains(auth, "Credential=AK/") {
		w.WriteHeader(403)
		io.WriteString(w, `<Error><Code>InvalidAccessKeyId</Code></Error>`)
		return
	}
	// Re-sign the request as received and compare.
	body, _ := io.ReadAll(r.Body)
	sum := sha256.Sum256(body)
	if r.Method == "PUT" && r.Header.Get("x-amz-content-sha256") != hex.EncodeToString(sum[:]) {
		w.WriteHeader(400)
		io.WriteString(w, `<Error><Code>XAmzContentSHA256Mismatch</Code></Error>`)
		return
	}
	chk := &S3{Region: "auto", AccessKey: "AK", SecretKey: "SK", now: func() time.Time {
		t, _ := time.Parse("20060102T150405Z", r.Header.Get("x-amz-date"))
		return t
	}}
	re, _ := http.NewRequest(r.Method, "http://"+r.Host+r.URL.RequestURI(), nil)
	for _, h := range []string{"Content-Type", "Range"} {
		if v := r.Header.Get(h); v != "" {
			re.Header.Set(h, v)
		}
	}
	chk.sign(re, r.Header.Get("x-amz-content-sha256"))
	if re.Header.Get("Authorization") != auth {
		w.WriteHeader(403)
		io.WriteString(w, `<Error><Code>SignatureDoesNotMatch</Code></Error>`)
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/bkt") {
		w.WriteHeader(404)
		io.WriteString(w, `<Error><Code>NoSuchBucket</Code></Error>`)
		return
	}
	key := strings.TrimPrefix(strings.TrimPrefix(r.URL.Path, "/bkt"), "/")
	switch {
	case r.Method == "GET" && key == "":
		prefix := r.URL.Query().Get("prefix")
		var keys []string
		for k := range f.objs {
			if strings.HasPrefix(k, prefix) {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		start := 0
		if tok := r.URL.Query().Get("continuation-token"); tok != "" {
			for i, k := range keys {
				if k == tok {
					start = i
				}
			}
		}
		end := min(start+2, len(keys)) // tiny pages to exercise paging
		var b strings.Builder
		b.WriteString("<ListBucketResult>")
		for _, k := range keys[start:end] {
			b.WriteString("<Contents><Key>" + k + "</Key><Size>" + strconv.Itoa(len(f.objs[k])) + "</Size></Contents>")
		}
		if end < len(keys) {
			b.WriteString("<IsTruncated>true</IsTruncated><NextContinuationToken>" + keys[end] + "</NextContinuationToken>")
		}
		b.WriteString("</ListBucketResult>")
		io.WriteString(w, b.String())
	case r.Method == "PUT":
		f.objs[key] = body
	case r.Method == "GET":
		b, ok := f.objs[key]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `<Error><Code>NoSuchKey</Code></Error>`)
			return
		}
		w.Write(b)
	case r.Method == "DELETE":
		delete(f.objs, key)
		w.WriteHeader(204)
	}
}

func exerciseDest(t *testing.T, d Dest) {
	ctx := context.Background()
	put := func(name, s string) {
		sum := sha256.Sum256([]byte(s))
		if err := d.Put(ctx, name, strings.NewReader(s), int64(len(s)), hex.EncodeToString(sum[:])); err != nil {
			t.Fatalf("put %s: %v", name, err)
		}
	}
	put("blobs/aa", "one")
	put("blobs/bb", "two!")
	put("blobs/cc", "3")
	put("manifests/0001.cacx", "m")
	objs, err := d.List(ctx, "blobs/")
	if err != nil || len(objs) != 3 || objs[1].Name != "blobs/bb" || objs[1].Size != 4 {
		t.Fatalf("list: %v %+v", err, objs)
	}
	rc, err := d.Get(ctx, "blobs/bb")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "two!" {
		t.Fatalf("get %q", b)
	}
	if _, err := d.Get(ctx, "blobs/zz"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing object: %v", err)
	}
	if err := d.Delete(ctx, "blobs/aa"); err != nil {
		t.Fatal(err)
	}
	if err := d.Delete(ctx, "blobs/aa"); err != nil {
		t.Fatalf("deleting twice is fine: %v", err)
	}
	if objs, _ := d.List(ctx, "blobs/"); len(objs) != 2 {
		t.Fatalf("after delete: %+v", objs)
	}
	if err := d.Put(ctx, "../evil", strings.NewReader("x"), 1, ""); err == nil {
		t.Fatal("a bad name must be refused")
	}
}

func TestFolderDest(t *testing.T) { exerciseDest(t, Folder{Root: t.TempDir()}) }

func TestS3Dest(t *testing.T) {
	f := &fakeS3{objs: map[string][]byte{"other/keep": []byte("x")}, t: t}
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := &S3{Endpoint: srv.URL, Region: "auto", Bucket: "bkt", Prefix: "cac", AccessKey: "AK", SecretKey: "SK"}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	exerciseDest(t, c)
	if _, ok := f.objs["cac/blobs/bb"]; !ok {
		t.Fatalf("objects must live under the prefix: %v", f.objs)
	}
	if _, ok := f.objs["other/keep"]; !ok {
		t.Fatal("objects outside the prefix must be left alone")
	}

	bad := *c
	bad.SecretKey = "wrong"
	if _, err := bad.List(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "secret key") {
		t.Fatalf("wrong secret: %v", err)
	}
	nob := *c
	nob.Bucket = "nope"
	if _, err := nob.List(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "bucket") {
		t.Fatalf("missing bucket: %v", err)
	}
	for _, ep := range []string{"ftp://x", "https://h/path", "https://u:p@h", "nohost"} {
		v := *c
		v.Endpoint = ep
		if v.Validate() == nil {
			t.Errorf("endpoint %q should be refused", ep)
		}
	}
}
