package stirshaken

import (
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/pquerna/cachecontrol/cacheobject"
	"golang.org/x/sync/singleflight"
)

// Fetcher returns the certificate chain an x5u URL serves, leaf first.
type Fetcher func(url string) ([]*x509.Certificate, error)

// ParseChain reads every CERTIFICATE block of a PEM bundle, in order.
func ParseChain(data []byte) ([]*x509.Certificate, error) {
	var chain []*x509.Certificate
	for {
		var block *pem.Block
		block, data = pem.Decode(data)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse cert: %w", err)
		}
		chain = append(chain, cert)
	}
	if len(chain) == 0 {
		return nil, errors.New("no PEM CERTIFICATE found")
	}
	return chain, nil
}

const (
	fetchTimeout  = 5 * time.Second
	fetchMaxBody  = 1 << 20
	fetchCacheTTL = 24 * time.Hour // ATIS-1000074 §5.3.1 without Cache-Control
)

// httpsFetcher GETs certificate resources under ATIS-1000074 §5.3.1:
// https on port 443 or 8443, no userinfo, query or fragment, no
// redirects, and a 200 response.
type httpsFetcher struct {
	client *http.Client
	ports  map[string]bool // "" is the scheme's default
	now    func() time.Time

	mu    sync.Mutex
	cache map[string]cachedChain
	crls  map[string]*x509.RevocationList // until NextUpdate
	group singleflight.Group
}

type cachedChain struct {
	chain   []*x509.Certificate
	expires time.Time
}

func newHTTPSFetcher(client *http.Client) *httpsFetcher {
	client.Timeout = fetchTimeout
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &httpsFetcher{client: client, ports: map[string]bool{"": true, "443": true, "8443": true}, now: time.Now, cache: map[string]cachedChain{}, crls: map[string]*x509.RevocationList{}}
}

var defaultFetcher = newHTTPSFetcher(&http.Client{})

// HTTPFetchCert is the default Fetcher: the chain at an https x5u URL,
// cached as its Cache-Control allows (24 hours without one), never past
// the leaf's expiry.
func HTTPFetchCert(rawURL string) ([]*x509.Certificate, error) { return defaultFetcher.chain(rawURL) }

func (f *httpsFetcher) chain(rawURL string) ([]*x509.Certificate, error) {
	f.mu.Lock()
	c, ok := f.cache[rawURL]
	f.mu.Unlock()
	if ok && f.now().Before(c.expires) {
		return c.chain, nil
	}
	v, err, _ := f.group.Do(rawURL, func() (any, error) {
		// A fetch that finished while this caller waited left its chain.
		f.mu.Lock()
		c, ok := f.cache[rawURL]
		f.mu.Unlock()
		if ok && f.now().Before(c.expires) {
			return c.chain, nil
		}
		body, resp, err := f.get(rawURL)
		if err != nil {
			return nil, err
		}
		chain, err := ParseChain(body)
		if err != nil {
			return nil, err
		}
		if expires := cacheUntil(resp, f.now()); expires.After(f.now()) {
			f.mu.Lock()
			f.cache[rawURL] = cachedChain{chain, minTime(expires, chain[0].NotAfter)}
			f.mu.Unlock()
		}
		return chain, nil
	})
	if err != nil {
		return nil, err
	}
	return v.([]*x509.Certificate), nil
}

// get fetches rawURL under the x5u rules, returning the body and the
// response it came in.
func (f *httpsFetcher) get(rawURL string) ([]byte, *http.Response, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, nil, fmt.Errorf("x5u %q: %w", rawURL, err)
	}
	switch {
	case u.Scheme != "https":
		return nil, nil, fmt.Errorf("x5u %q: not https (ATIS-1000074 §5.3.1)", rawURL)
	case !f.ports[u.Port()]:
		return nil, nil, fmt.Errorf("x5u %q: port %s is not 443 or 8443 (ATIS-1000074 §5.3.1)", rawURL, u.Port())
	case u.User != nil, u.RawQuery != "", u.ForceQuery, u.Fragment != "":
		return nil, nil, fmt.Errorf("x5u %q: userinfo, query or fragment (ATIS-1000074 §5.3.1)", rawURL)
	}
	resp, err := f.client.Get(rawURL)
	if err != nil {
		return nil, nil, fmt.Errorf("GET %s: %w", rawURL, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("GET %s: %s", rawURL, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, fetchMaxBody+1))
	if err != nil {
		return nil, nil, fmt.Errorf("GET %s: %w", rawURL, err)
	}
	if len(body) > fetchMaxBody {
		return nil, nil, fmt.Errorf("GET %s: body over %d bytes", rawURL, fetchMaxBody)
	}
	return body, resp, nil
}

// cacheUntil is when a response stops being fresh for a fetcher that
// cannot revalidate: now for no-store, no-cache or an unparsable
// Cache-Control (RFC 9111 §5.2.2), else max-age, or 24 hours without one
// (ATIS-1000074 §5.3.1), less the response's Age. The directives are read
// by pquerna/cachecontrol, every Cache-Control field together.
func cacheUntil(resp *http.Response, now time.Time) time.Time {
	cc, err := cacheobject.ParseResponseCacheControl(strings.Join(resp.Header.Values("Cache-Control"), ", "))
	if err != nil || cc.NoStore || cc.NoCachePresent {
		return now
	}
	ttl := fetchCacheTTL
	if cc.MaxAge >= 0 {
		ttl = time.Duration(cc.MaxAge) * time.Second
	}
	if age, err := strconv.Atoi(resp.Header.Get("Age")); err == nil && age > 0 {
		ttl -= time.Duration(age) * time.Second
	}
	return now.Add(ttl)
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

// FileFetchCert is a Fetcher over chains a caller holds in memory, by URL,
// leaf first, for scenarios and tests that serve certs out of band.
func FileFetchCert(chains map[string][]*x509.Certificate) Fetcher {
	return func(url string) ([]*x509.Certificate, error) {
		chain, ok := chains[url]
		if !ok {
			return nil, fmt.Errorf("no cert registered for url %q", url)
		}
		return chain, nil
	}
}
