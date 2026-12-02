package cdn

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"
)

// Resolver resolves a hostname through a DNS-over-HTTPS JSON endpoint, the
// representation served by https://doh.pub/dns-query (Tencent) and other
// public resolvers. Every address in the answer is warmed, which is how the
// same content lands on several CDN edge nodes.
type Resolver struct {
	endpoint string
	v6       bool
	client   *http.Client

	mu    sync.Mutex
	cache map[string]dnsEntry
}

type dnsEntry struct {
	ips     []netip.Addr
	expires time.Time
}

// NewResolver creates a resolver for endpoint (e.g. https://doh.pub/dns-query).
func NewResolver(endpoint string, includeIPv6 bool) *Resolver {
	return &Resolver{
		endpoint: endpoint, v6: includeIPv6,
		client: &http.Client{Timeout: 10 * time.Second}, cache: map[string]dnsEntry{},
	}
}

// Lookup returns every A (and optionally AAAA) address of host, following at
// most a few CNAME hops. Answers are cached for their DNS TTL.
func (r *Resolver) Lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	e, ok := r.cache[host]
	r.mu.Unlock()
	if ok && time.Now().Before(e.expires) {
		return e.ips, nil
	}
	ips, ttl, err := r.resolve(ctx, host)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	r.cache[host] = dnsEntry{ips: ips, expires: time.Now().Add(ttl)}
	r.mu.Unlock()
	return ips, nil
}

type dohAnswer struct {
	Name string `json:"name"`
	Type int    `json:"type"`
	TTL  uint32 `json:"TTL"`
	Data string `json:"data"`
}

type dohReply struct {
	Status int         `json:"Status"`
	Answer []dohAnswer `json:"Answer"`
}

func (r *Resolver) resolve(ctx context.Context, host string) ([]netip.Addr, time.Duration, error) {
	cur := host
	for depth := 0; depth < 4; depth++ {
		var ips []netip.Addr
		var cname string
		ttl := uint32(300)
		seen := map[netip.Addr]bool{}
		types := []string{"A"}
		if r.v6 {
			types = append(types, "AAAA")
		}
		for _, qtype := range types {
			reply, err := r.query(ctx, cur, qtype)
			if err != nil {
				return nil, 0, err
			}
			for _, a := range reply.Answer {
				switch a.Type {
				case 1, 28:
					ip, err := netip.ParseAddr(strings.TrimSpace(a.Data))
					if err != nil || !ip.IsValid() || !ip.IsGlobalUnicast() {
						continue
					}
					if !seen[ip] {
						seen[ip] = true
						ips = append(ips, ip)
					}
					if a.TTL > 0 && a.TTL < ttl {
						ttl = a.TTL
					}
				case 5:
					if cname == "" {
						cname = strings.TrimSuffix(a.Data, ".")
					}
				}
			}
		}
		if len(ips) > 0 {
			sort.Slice(ips, func(i, j int) bool {
				if ips[i].Is4() != ips[j].Is4() {
					return ips[i].Is4()
				}
				return ips[i].String() < ips[j].String()
			})
			return ips, clampTTL(ttl), nil
		}
		if cname == "" || cname == cur {
			break
		}
		cur = cname
	}
	return nil, 0, fmt.Errorf("DoH 未返回 %s 的地址", host)
}

func (r *Resolver) query(ctx context.Context, host, qtype string) (*dohReply, error) {
	sep := "?"
	if strings.Contains(r.endpoint, "?") {
		sep = "&"
	}
	u := r.endpoint + sep + "name=" + url.QueryEscape(host) + "&type=" + qtype
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/dns-json")
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		return nil, fmt.Errorf("DoH HTTP %d", resp.StatusCode)
	}
	var reply dohReply
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&reply); err != nil {
		return nil, err
	}
	if reply.Status != 0 {
		return nil, fmt.Errorf("DoH 状态码 %d", reply.Status)
	}
	return &reply, nil
}

func clampTTL(ttl uint32) time.Duration {
	d := time.Duration(ttl) * time.Second
	if d < time.Minute {
		d = time.Minute
	}
	if d > time.Hour {
		d = time.Hour
	}
	return d
}
