package csip

import (
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo/sip"
)

type ContactBinding struct {
	URI       string
	Addr      string // 优先记录实际来源 IP:Port，如 192.168.105.7:36465
	ExpiresAt time.Time
}

type ContactManager struct {
	mu    sync.RWMutex
	store map[string]map[string]ContactBinding // aor -> contactURI -> binding
}

func NewContactManager() *ContactManager {
	return &ContactManager{
		store: make(map[string]map[string]ContactBinding),
	}
}

func (r *ContactManager) Upsert(aor, contactURI, addr string, expires int) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if expires <= 0 {
		if contacts, ok := r.store[aor]; ok {
			delete(contacts, contactURI)
			if len(contacts) == 0 {
				delete(r.store, aor)
			}
		}
		return
	}

	contacts, ok := r.store[aor]
	if !ok {
		contacts = make(map[string]ContactBinding)
		r.store[aor] = contacts
	}
	contacts[contactURI] = ContactBinding{
		URI:       contactURI,
		Addr:      addr,
		ExpiresAt: time.Now().Add(time.Duration(expires) * time.Second),
	}
}

func (r *ContactManager) RemoveAll(aor string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.store, aor)
}

func (r *ContactManager) List(aor string) []ContactBinding {
	r.mu.RLock()
	defer r.mu.RUnlock()

	now := time.Now()
	contacts := r.store[aor]
	var out []ContactBinding
	for k, b := range contacts {
		if now.Before(b.ExpiresAt) {
			out = append(out, b)
		} else {
			delete(contacts, k)
		}
	}
	return out
}

func (r *ContactManager) LatestAddr(aor string) (string, bool) {
	bindings := r.List(aor)
	if len(bindings) == 0 {
		return "", false
	}
	latest := bindings[0]
	for _, b := range bindings[1:] {
		if b.ExpiresAt.After(latest.ExpiresAt) {
			latest = b
		}
	}
	return latest.Addr, latest.Addr != ""
}

func (r *ContactManager) HandleRegisterReq(req *sip.Request) error {
	var (
		toHdr      = req.To()
		contactHdr = req.GetHeader("Contact")
		targetAOR  = fmt.Sprintf("sip:%s@%s", toHdr.Address.User, toHdr.Address.Host)
		expires    = ParseExpiresHeader(req, 3600)
	)

	log.Printf(
		"[HandleRegisterReq] 收到 from=%s (%s) to=%s (%s) aor=%q",
		req.From().Address.String(), req.Source(),
		req.To().Address.String(), req.Destination(),
		targetAOR,
	)

	switch {
	case contactHdr == nil:
		bindings := r.List(targetAOR)
		for _, b := range bindings {
			rem := int(time.Until(b.ExpiresAt).Seconds())
			if rem < 0 {
				rem = 0
			}
			// res.AppendHeader(sip.NewHeader("Contact", log.Sprintf("%s%s>;expires=%d", "<", b.URI, rem)))
		}
		log.Printf("[REGISTER] 查询 %s -> %d 条绑定", targetAOR, len(bindings))
	case strings.TrimSpace(contactHdr.Value()) == "*":
		r.RemoveAll(targetAOR)
		// res.AppendHeader(sip.NewHeader("Expires", "0"))
		log.Printf("[REGISTER] 全量注销 %s", targetAOR)
	default:
		uri := cleanContactURI(contactHdr.Value())
		r.Upsert(targetAOR, uri, req.Source(), expires)
		// if expires > 0 {
		// 	res.AppendHeader(sip.NewHeader("Contact", log.Sprintf("%s%s>;expires=%d", "<", uri, expires)))
		// }
		// res.AppendHeader(sip.NewHeader("Expires", strconv.Itoa(expires)))
		log.Printf("[REGISTER] 更新绑定 %s -> %s (src=%s, expires=%d)", targetAOR, uri, req.Source(), expires)
	}

	return nil
}
