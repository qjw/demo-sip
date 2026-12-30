package csip

import (
	"log"

	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
)

func Authn(
	username, password, nonce, realm string,
	callback func(req *sip.Request) error,
) func(*sip.Request, sip.ServerTransaction) {
	return func(req *sip.Request, tx sip.ServerTransaction) {
		authHdr := req.GetHeader("Authorization")
		log.Printf("收到 REGISTER from=%s hasAuth=%v", req.Source(), authHdr != nil)

		if authHdr == nil {
			res := sip.NewResponseFromRequest(req, 401, "Unauthorized", nil)
			chal := &digest.Challenge{
				Realm:     realm,
				Nonce:     nonce,
				Algorithm: "MD5",
			}
			res.AppendHeader(sip.NewHeader("WWW-Authenticate", chal.String()))
			if err := tx.Respond(res); err != nil {
				log.Printf("发送 401 失败: %v", err)
			}
			log.Printf("返回 401 Unauthorized + WWW-Authenticate")
			return
		}

		rawAuth := authHdr.Value()
		log.Printf("[Server] 收到 Authorization: %s", rawAuth)

		cred, err := digest.ParseCredentials(rawAuth)
		if err != nil {
			log.Printf("[Server] 解析 Authorization 失败: %v", err)
			_ = tx.Respond(sip.NewResponseFromRequest(req, 401, "Unauthorized", nil))
			return
		}

		var qopList []string
		if cred.QOP != "" {
			qopList = []string{cred.QOP}
		}

		expectedCred, err := digest.Digest(
			&digest.Challenge{
				Realm:     realm,
				Nonce:     nonce,
				Algorithm: cred.Algorithm,
				QOP:       qopList,
			},
			digest.Options{
				Method:   "REGISTER",
				URI:      cred.URI,
				Username: username,
				Password: password,
				Count:    cred.Nc,
				Cnonce:   cred.Cnonce,
			},
		)
		if err != nil ||
			cred.Username != username ||
			cred.Realm != realm ||
			cred.Nonce != nonce ||
			cred.Response != expectedCred.Response {
			log.Print("[Server] 鉴权失败，返回 401")
			res := sip.NewResponseFromRequest(req, 401, "Unauthorized", nil)
			chal := &digest.Challenge{
				Realm:     realm,
				Nonce:     nonce,
				Algorithm: "MD5",
			}
			res.AppendHeader(sip.NewHeader("WWW-Authenticate", chal.String()))
			_ = tx.Respond(res)
			return
		}

		if callback != nil {
			if err := callback(req); err != nil {
				log.Printf("[Server] Callback 失败: %v", err)
				_ = tx.Respond(sip.NewResponseFromRequest(req, 401, "Unauthorized", nil))
				return
			}
		}

		res := sip.NewResponseFromRequest(req, 200, "OK", nil)
		if contact := req.GetHeader("Contact"); contact != nil {
			res.AppendHeader(contact)
		}
		if expires := req.GetHeader("Expires"); expires != nil {
			res.AppendHeader(expires)
		} else {
			res.AppendHeader(sip.NewHeader("Expires", "3600"))
		}
		if err := tx.Respond(res); err != nil {
			log.Printf("[Server] 发送 200 OK 失败: %v", err)
			return
		}
		log.Print("[Server] 鉴权通过，返回 200 OK")
	}
}
