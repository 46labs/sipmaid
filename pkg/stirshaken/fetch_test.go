package stirshaken

import (
	"bytes"
	"crypto/x509"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pemChain(certs ...*x509.Certificate) []byte {
	var b bytes.Buffer
	for _, c := range certs {
		_ = pem.Encode(&b, &pem.Block{Type: "CERTIFICATE", Bytes: c.Raw})
	}
	return b.Bytes()
}

// testFetcher is an httpsFetcher for srv, its port allowed as 443 is.
func testFetcher(t *testing.T, srv *httptest.Server) *httpsFetcher {
	f := newHTTPSFetcher(srv.Client())
	u, err := url.Parse(srv.URL)
	require.NoError(t, err)
	f.ports[u.Port()] = true
	return f
}

// TestHTTPSFetcherRules: the x5u rules of ATIS-1000074 §5.3.1.
func TestHTTPSFetcherRules(t *testing.T) {
	root, leaf, _ := makeTestSTICA(t)
	var hits atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("/chain.pem", func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write(pemChain(leaf, root))
	})
	mux.HandleFunc("/moved.pem", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/chain.pem", http.StatusFound)
	})
	mux.HandleFunc("/missing.pem", http.NotFound)
	mux.HandleFunc("/huge.pem", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat("x", fetchMaxBody+1)))
	})
	srv := httptest.NewTLSServer(mux)
	defer srv.Close()
	f := testFetcher(t, srv)
	host := strings.TrimPrefix(srv.URL, "https://")

	chain, err := f.chain(srv.URL + "/chain.pem")
	require.NoError(t, err)
	require.Len(t, chain, 2, "the leaf and the cert served beside it")
	assert.Equal(t, leaf.Raw, chain[0].Raw)

	for _, tc := range []struct{ url, err string }{
		{"http://" + host + "/chain.pem", "not https"},
		{"https://127.0.0.1:9443/chain.pem", "not 443 or 8443"},
		{"https://user@" + host + "/chain.pem", "userinfo"},
		{srv.URL + "/chain.pem?v=1", "query"},
		{srv.URL + "/chain.pem#x", "fragment"},
		{srv.URL + "/moved.pem", "302"},
		{srv.URL + "/missing.pem", "404"},
		{srv.URL + "/huge.pem", "body over"},
	} {
		_, err := f.chain(tc.url)
		assert.ErrorContains(t, err, tc.err, tc.url)
	}
}

// TestHTTPSFetcherCache: a chain is reused per Cache-Control, 24 hours
// without one, and never past its leaf's NotAfter.
func TestHTTPSFetcherCache(t *testing.T) {
	_, leaf, _ := makeTestSTICA(t) // NotAfter in 24 hours
	for _, tc := range []struct {
		name   string
		header string
		after  time.Duration
		hits   int32
	}{
		{"max-age reused", "max-age=600", 5 * time.Minute, 1},
		{"max-age expired", "max-age=600", 11 * time.Minute, 2},
		{"no-store", "no-store", time.Second, 2},
		{"no-store after max-age", "max-age=600, no-store", time.Second, 2},
		{"quoted max-age", `max-age="0"`, time.Second, 2},
		{"invalid max-age is stale", "max-age=bogus", time.Second, 2},
		{"no-cache with max-age", "no-cache, max-age=600", time.Second, 2},
		{"default 24 hours", "", 23 * time.Hour, 1},
		{"leaf expired", "max-age=604800", 25 * time.Hour, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				if tc.header != "" {
					w.Header().Set("Cache-Control", tc.header)
				}
				_, _ = w.Write(pemChain(leaf))
			}))
			defer srv.Close()
			f := testFetcher(t, srv)
			now := time.Now()
			f.now = func() time.Time { return now }
			_, err := f.chain(srv.URL)
			require.NoError(t, err)
			now = now.Add(tc.after)
			_, err = f.chain(srv.URL)
			require.NoError(t, err)
			assert.Equal(t, tc.hits, hits.Load())
		})
	}
}

// TestHTTPSFetcherCacheHeaders: Age counts against the lifetime, the
// 24-hour default too, and every Cache-Control field is read.
func TestHTTPSFetcherCacheHeaders(t *testing.T) {
	_, leaf, _ := makeTestSTICA(t)
	for _, tc := range []struct {
		name    string
		headers http.Header
		after   time.Duration
		hits    int32
	}{
		{"Age against max-age", http.Header{"Cache-Control": {"max-age=600"}, "Age": {"590"}}, time.Minute, 2},
		{"Age against the default", http.Header{"Age": {"86000"}}, 10 * time.Minute, 2},
		{"no-store in a second field", http.Header{"Cache-Control": {"max-age=600", "no-store"}}, time.Second, 2},
		{"Last-Modified leaves the default", http.Header{"Last-Modified": {time.Now().UTC().Format(http.TimeFormat)}}, time.Hour, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hits atomic.Int32
			srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				hits.Add(1)
				for k, vs := range tc.headers {
					for _, v := range vs {
						w.Header().Add(k, v)
					}
				}
				_, _ = w.Write(pemChain(leaf))
			}))
			defer srv.Close()
			f := testFetcher(t, srv)
			now := time.Now()
			f.now = func() time.Time { return now }
			_, err := f.chain(srv.URL)
			require.NoError(t, err)
			now = now.Add(tc.after)
			_, err = f.chain(srv.URL)
			require.NoError(t, err)
			assert.Equal(t, tc.hits, hits.Load())
		})
	}
}

func TestParseChain(t *testing.T) {
	root, leaf, _ := makeTestSTICA(t)
	chain, err := ParseChain(append(pemChain(leaf), pemChain(root)...))
	require.NoError(t, err)
	require.Len(t, chain, 2)
	assert.Equal(t, leaf.Raw, chain[0].Raw, "leaf first")
	_, err = ParseChain([]byte("not pem"))
	assert.Error(t, err)
}
