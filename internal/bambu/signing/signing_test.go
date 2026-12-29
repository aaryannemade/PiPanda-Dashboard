package signing

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const (
	fakeCert = "-----BEGIN CERTIFICATE-----\nx\n-----END CERTIFICATE-----\n"
	fakeCRL  = "-----BEGIN X509 CRL-----\nx\n-----END X509 CRL-----\n"
)

func TestMatchesZig(t *testing.T) {
	raw, err := os.ReadFile("../testdata/zig-reference.json")
	if err != nil {
		t.Fatal(err)
	}
	key, err := os.ReadFile("../testdata/test-key.pem")
	if err != nil {
		t.Fatal(err)
	}
	var reference struct {
		Signed []struct{ Payload, Wire string }
	}
	if err := json.Unmarshal(raw, &reference); err != nil {
		t.Fatal(err)
	}
	if len(reference.Signed) == 0 {
		t.Fatal("no reference cases")
	}
	// The certificate id is the only part the reference does not list apart.
	var envelope struct{ Header header }
	if err := json.Unmarshal([]byte(reference.Signed[0].Wire), &envelope); err != nil {
		t.Fatal(err)
	}
	signer, err := NewSigner(Credentials{Cert: fakeCert, CRL: fakeCRL, CertID: envelope.Header.CertID, Key: string(key)})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range reference.Signed {
		wire, err := signer.Sign([]byte(c.Payload), "123<&>")
		if err != nil {
			t.Fatal(err)
		}
		if string(wire) != c.Wire {
			t.Errorf("signed command differs\n got %s\nwant %s", wire, c.Wire)
		}
	}
	if _, err := signer.Sign([]byte(`{"system":{}}`), "1"); err == nil {
		t.Error("a command outside `print` was signed")
	}
}

func TestBlobCipherKnownAnswer(t *testing.T) {
	counter, _ := hex.DecodeString("303c8f522a171b9a40dc890100000002")
	keys := blobRoundKeys()
	out := blobBlock([16]byte(counter), &keys)
	if got := hex.EncodeToString(out[:]); got != "c6bf1cc1b40dcc16443034d6dabe7b81" {
		t.Fatalf("got %s", got)
	}
}

// makeBlob wraps a key the way Bambu's certificate service does.
func makeBlob(key *rsa.PrivateKey) string {
	width := len(key.Primes[0].Bytes())
	data := make([]byte, 32+5*width)
	binary.LittleEndian.PutUint32(data, 0x534b4559)
	binary.LittleEndian.PutUint32(data[4:], 1)
	for i, value := range []*big.Int{key.Primes[0], key.Primes[1], key.Precomputed.Dp, key.Precomputed.Dq, key.Precomputed.Qinv} {
		binary.LittleEndian.PutUint32(data[12+4*i:], uint32(width))
		value.FillBytes(data[32+i*width : 32+(i+1)*width])
	}
	blob := make([]byte, blobHeader)
	_, _ = rand.Read(blob[:12])
	binary.LittleEndian.PutUint32(blob[28:], uint32(len(data)))
	return base64.StdEncoding.EncodeToString(append(blob, blobXOR(blob[:12], data)...))
}

func issue(t *testing.T, key *rsa.PrivateKey, from, to time.Time) string {
	t.Helper()
	issuer := &x509.Certificate{Subject: pkix.Name{CommonName: "GLOF-test.bambulab.com"}}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(0xabc), Subject: pkix.Name{CommonName: "app"}, NotBefore: from, NotAfter: to}
	der, err := x509.CreateCertificate(rand.Reader, leaf, issuer, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestProvision(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	now := time.Now()
	valid := issue(t, key, now.Add(-time.Hour), now.Add(time.Hour))
	ok := map[string]any{"code": 0, "cert": valid, "key": makeBlob(key), "crl": []string{fakeCRL}}
	with := func(name string, value any) map[string]any {
		out := map[string]any{}
		for k, v := range ok {
			out[k] = v
		}
		out[name] = value
		return out
	}
	for name, c := range map[string]struct {
		status int
		reply  map[string]any
		err    string
	}{
		"valid":        {200, ok, ""},
		"wrong key":    {200, with("key", makeBlob(other)), "does not match"},
		"expired":      {200, with("cert", issue(t, key, now.Add(-2*time.Hour), now.Add(-time.Hour))), "not currently valid"},
		"no crl":       {200, with("crl", nil), "revocation"},
		"damaged blob": {200, with("key", "AAAA"), "framing"},
		"rejected":     {403, with("code", 4), "code 4"},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer tok" || r.Header.Get("X-BBL-Client-Name") != "BambuHandy" {
					t.Error("wrong request headers")
				}
				if !strings.HasSuffix(r.URL.Path, "/cert") || r.URL.Query().Get("aes256") == "" {
					t.Errorf("wrong request path %s", r.URL.Path)
				}
				w.WriteHeader(c.status)
				_ = json.NewEncoder(w).Encode(c.reply)
			}))
			defer server.Close()
			got, err := Provision(context.Background(), server.Client(), server.URL, "tok")
			if c.err != "" {
				if err == nil || !strings.Contains(err.Error(), c.err) {
					t.Fatalf("err = %v, want %q", err, c.err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.CertID != "0abcCN=GLOF-test.bambulab.com" {
				t.Errorf("cert id %q", got.CertID)
			}
			if _, err := NewSigner(*got); err != nil {
				t.Errorf("credentials are unusable: %v", err)
			}
		})
	}
}
