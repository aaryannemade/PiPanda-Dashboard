// Package signing wraps printer commands in the RSA-SHA256 envelope that
// Bambu's authorization-control firmware requires for `print` commands.
//
// The printer verifies the exact payload bytes, not a canonical form, so a
// command is serialised once and those same bytes are signed and sent.
//
// Protocol references:
//
//	https://github.com/Doridian/OpenBambuAPI/blob/main/cloud-x509-auth.md
//	https://github.com/schwarztim/bambu-mcp (MIT)
package signing

import (
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"time"
)

// Credentials is one app certificate with its private key, in PEM form.
type Credentials struct {
	Cert, CRL, CertID, Key string
	NotBefore, NotAfter    time.Time
}

type Signer struct {
	key         *rsa.PrivateKey
	certID      string
	Certificate string
	CRL         string
}

func NewSigner(c Credentials) (*Signer, error) {
	block, _ := pem.Decode([]byte(c.Key))
	if block == nil {
		return nil, errors.New("signing key is not PEM")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, errors.New("signing key is not a valid PKCS#8 key")
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("signing key is not RSA")
	}
	if c.CertID == "" || !strings.HasPrefix(c.Cert, "-----BEGIN CERTIFICATE-----") || !strings.Contains(c.CRL, "-----BEGIN X509 CRL-----") {
		return nil, errors.New("signing certificate or revocation list is missing")
	}
	return &Signer{key: key, certID: c.CertID, Certificate: c.Cert, CRL: c.CRL}, nil
}

// Marshal encodes v without Go's default HTML escaping.
func Marshal(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

type header struct {
	Version    string `json:"sign_ver"`
	Algorithm  string `json:"sign_alg"`
	Signature  string `json:"sign_string"`
	CertID     string `json:"cert_id"`
	PayloadLen int    `json:"payload_len"`
}

// Sign wraps an already serialised {"print":{...}} payload. The user id sits
// next to `print`, inside both the signature and the sent bytes.
func (s *Signer) Sign(payload []byte, userID string) ([]byte, error) {
	if !bytes.HasPrefix(payload, []byte(`{"print":`)) || payload[len(payload)-1] != '}' {
		return nil, errors.New("only print commands are signed")
	}
	user, err := Marshal(userID)
	if err != nil {
		return nil, err
	}
	body := bytes.Join([][]byte{payload[:len(payload)-1], []byte(`,"user_id":`), user, []byte("}")}, nil)
	digest := sha256.Sum256(body)
	signature, err := rsa.SignPKCS1v15(nil, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return nil, err
	}
	head, err := Marshal(header{"v1.0", "RSA_SHA256", base64.StdEncoding.EncodeToString(signature), s.certID, len(body)})
	if err != nil {
		return nil, err
	}
	return bytes.Join([][]byte{body[:len(body)-1], []byte(`,"header":`), head, []byte("}")}, nil), nil
}
