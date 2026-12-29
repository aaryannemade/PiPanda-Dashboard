package signing

import (
	"context"
	"crypto"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"time"

	"git.hellish.dev/adg/pipanda-dashboard/internal/fetch"
)

// Protocol references (independent implementation, no upstream library code):
//
//	https://github.com/lordbagel42/bambu-rea/blob/main/pkg/bambu/cloud/iotcert.go
//	https://github.com/ClusterM/open-bamboo-networking/blob/master/research/10.02-secrets.md
//
// The app id and service certificate identify the public Bambu app, not a user
// or a printer.
const appID = "GLOF3813734089-af70cf3b000006c7d872272593fe"

const serviceCert = `-----BEGIN CERTIFICATE-----
MIIDeTCCAmGgAwIBAgIUGpX26HEycYnaaCUFwJr8F/UPCZIwDQYJKoZIhvcNAQEL
BQAwKDEmMCQGA1UEAwwdYXBwbGljYXRpb25fcm9vdC5iYW1idWxhYi5jb20wHhcN
MjQwNzI2MDE1MjI3WhcNMzQwNzI0MDE1MjI3WjAfMR0wGwYDVQQDDBRzZXJ2aWNl
LmJhbWJ1bGFiLmNvbTCCASIwDQYJKoZIhvcNAQEBBQADggEPADCCAQoCggEBAJ2z
wQvNAjA9lQe06o/Vv6JULHLn25NK706myDa4i9lmb3wqARNVi6aSWfxO3Cz9NklC
4dYAdFbgcEUXuJIcJBBZdgPO2GhnaeCUVWz/ucW2GCdPaBAkXZNDK56aPqfYwltI
sNJcUIvq0OmbFsI90l8zKTQzd8/zJcfm8lOBpAberwbEeHCQfDxUWpNyrAuGJlkD
cmxraAjzBXQjAyMT+kK+KPOqhJICu5SXP87WGlzw8sfrdLl7J2vhtXpzRC67vtv6
uD6aqq5f2OaRxHRUyqeDY/adiWE9Qeb9amkRMcQiUJ0IQJZ4wDSMNpZe0guXLkl5
LPdPU249Bu86H5eDf5ECAwEAAaOBozCBoDAJBgNVHRMEAjAAMAsGA1UdDwQEAwID
uDAdBgNVHQ4EFgQUb/FHYnyT++aiAcbhmQsDIMw/C+kwZwYDVR0jBGAwXqFGpEQw
QjELMAkGA1UEBhMCQ04xIjAgBgNVBAoMGUJCTCBUZWNobm9sb2dpZXMgQ28uLCBM
dGQxDzANBgNVBAMMBkJCTCBDQYIUGpX26HEycYnaaCUFwJr8F/UPCYgwDQYJKoZI
hvcNAQELBQADggEBAK3n3LsRPiT9dEKrteCvBhaO/nAhc3Ogpi5iw4yiSB6abIHy
a36oGCA7RDMaMizDxbmWqooasA3xWnWLaf83FPt8KTnG72hmRb/usjc8sqFQQPPX
/VZf8ITAILx7Nrh1yLKI31UtYLMgeGNA8sifQUVJFOLqcwEpqUvII5ZK1YZ/27lM
gmscseUC5s4MTVf+aT5Gxg/v8MI0kgzNKCUELx7HuMfz/Og7+BSS58piZ1vt8Mgq
VvhUVmCS9SnCnvkM57zOumHHlvoSf7u6eq7YQd6spdJBYS1Yf2KGxKG2uooT9VlX
Gq8Fcpo0F9pzYXX3kKeBJo1vl1/R54eAgd82rNg=
-----END CERTIFICATE-----
`

// Key blobs use AES-256-CTR with this nonstandard substitution table and the
// fixed wrapping key 00..1f.
var substitution = mustHex("" +
	"c5574d6c3a9505e0a3ba361fea51533b0e074e64500440e8626e9f2d708b2849" +
	"d5f9658d74687c6f0a6ab3af38fe7e8a477fb01600d40f13c9804aac8c4fa798" +
	"83945d48b4e93019039925bf8e41a0e4c3cf2cabd2321a0c11b5566315a6690b" +
	"88bb4c10cb75fa81f8cda1d697b726c69ef15fe5a987c7dc8f7a86209ad108c2" +
	"8409331bdd1efd0171da770dd7de93caa5d0e6608937c821597996ad2434b944" +
	"fcc1aef382464331e32e4bfb9255ed45766daa3ff55a91782206ffd9357d7bdb" +
	"54129cd8d3ee1742523ea4e7df9df2f4ef73f65eb15b18e29b58a82ae13d90b6" +
	"1cbd61eb23a26739f0bcb2f7852772cc29b81dbe66c42fce143c6bec5c2bc002")

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic(err)
	}
	return b
}

func xtime(b byte) byte {
	if b&0x80 != 0 {
		return b<<1 ^ 0x1b
	}
	return b << 1
}

func blobRoundKeys() [240]byte {
	var keys [240]byte
	for i := range 32 {
		keys[i] = byte(i)
	}
	rcon := byte(1)
	for at := 32; at < len(keys); at += 4 {
		word := [4]byte(keys[at-4 : at])
		switch at % 32 {
		case 0:
			word = [4]byte{substitution[word[1]] ^ rcon, substitution[word[2]], substitution[word[3]], substitution[word[0]]}
			rcon = xtime(rcon)
		case 16:
			for i := range word {
				word[i] = substitution[word[i]]
			}
		}
		for i := range word {
			keys[at+i] = keys[at-32+i] ^ word[i]
		}
	}
	return keys
}

func blobBlock(input [16]byte, keys *[240]byte) [16]byte {
	state := input
	for i := range state {
		state[i] ^= keys[i]
	}
	for round := 1; round <= 14; round++ {
		var next [16]byte
		for col := range 4 {
			for row := range 4 {
				next[col*4+row] = substitution[state[(col+row)%4*4+row]]
			}
		}
		if round != 14 {
			for i := 0; i < 16; i += 4 {
				a, b, c, d := next[i], next[i+1], next[i+2], next[i+3]
				all := a ^ b ^ c ^ d
				next[i] = a ^ all ^ xtime(a^b)
				next[i+1] = b ^ all ^ xtime(b^c)
				next[i+2] = c ^ all ^ xtime(c^d)
				next[i+3] = d ^ all ^ xtime(d^a)
			}
		}
		for i := range next {
			next[i] ^= keys[round*16+i]
		}
		state = next
	}
	return state
}

const blobHeader = 32

func blobXOR(nonce, data []byte) []byte {
	keys := blobRoundKeys()
	out := make([]byte, len(data))
	for at := 0; at < len(data); at += 16 {
		var counter [16]byte
		copy(counter[:12], nonce)
		binary.BigEndian.PutUint32(counter[12:], uint32(2+at/16))
		block := blobBlock(counter, &keys)
		for i := 0; i < 16 && at+i < len(data); i++ {
			out[at+i] = data[at+i] ^ block[i]
		}
	}
	return out
}

func privateKeyFromBlob(encoded string) (*rsa.PrivateKey, error) {
	blob, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(blob) < 64 || int(binary.LittleEndian.Uint32(blob[28:])) != len(blob)-blobHeader {
		return nil, errors.New("invalid key-blob framing")
	}
	data := blobXOR(blob[:12], blob[blobHeader:])
	defer clear(data)
	if binary.LittleEndian.Uint32(data) != 0x534b4559 || binary.LittleEndian.Uint32(data[4:]) != 1 {
		return nil, errors.New("unsupported key-blob format")
	}
	width := int(binary.LittleEndian.Uint32(data[12:]))
	if width < 64 || width > 256 || len(data) != 32+5*width {
		return nil, errors.New("invalid RSA CRT lengths")
	}
	for i := range 5 {
		if int(binary.LittleEndian.Uint32(data[12+4*i:])) != width {
			return nil, errors.New("unequal RSA CRT lengths")
		}
	}
	p := new(big.Int).SetBytes(data[32 : 32+width])
	q := new(big.Int).SetBytes(data[32+width : 32+2*width])
	one := big.NewInt(1)
	p1, q1 := new(big.Int).Sub(p, one), new(big.Int).Sub(q, one)
	if p1.Sign() <= 0 || q1.Sign() <= 0 {
		return nil, errors.New("invalid RSA primes")
	}
	lcm := new(big.Int).Mul(p1, q1)
	lcm.Div(lcm, new(big.Int).GCD(nil, nil, p1, q1))
	d := new(big.Int).ModInverse(big.NewInt(65537), lcm)
	if d == nil {
		return nil, errors.New("invalid RSA exponent")
	}
	key := &rsa.PrivateKey{
		PublicKey: rsa.PublicKey{N: new(big.Int).Mul(p, q), E: 65537},
		D:         d,
		Primes:    []*big.Int{p, q},
	}
	if err := key.Validate(); err != nil {
		return nil, errors.New("invalid RSA key")
	}
	key.Precompute()
	return key, nil
}

// Provision fetches a current app certificate and key with a Bambu login.
// Errors never include the request URL, which contains wrapped key material.
func Provision(ctx context.Context, client *http.Client, apiURL, accessToken string) (*Credentials, error) {
	sessionKey, nonce := make([]byte, 32), make([]byte, 12)
	_, _ = rand.Read(sessionKey)
	_, _ = rand.Read(nonce)
	defer clear(sessionKey)

	block, err := aes.NewCipher(sessionKey)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	service, err := parseCertificate(serviceCert)
	if err != nil {
		return nil, err
	}
	//nolint:staticcheck // Bambu's service only accepts PKCS#1 v1.5 here.
	wrapped, err := rsa.EncryptPKCS1v15(rand.Reader, service.PublicKey.(*rsa.PublicKey), sessionKey)
	if err != nil {
		return nil, err
	}
	// Bambu wants URL-safe base64 with its padding.
	app := base64.URLEncoding.EncodeToString(gcm.Seal(nonce, nonce, []byte(appID), nil))
	url := fmt.Sprintf("%s/v1/iot-service/api/user/applications/%s/cert?aes256=%s&ver=1",
		apiURL, app, base64.URLEncoding.EncodeToString(wrapped))

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, errors.New("could not build the certificate request")
	}
	device := make([]byte, 16)
	_, _ = rand.Read(device)
	for name, value := range map[string]string{
		"Authorization": "Bearer " + accessToken, "User-Agent": "Handy/4.3.0", "Accept": "application/json",
		"X-BBL-Client-Type": "app", "X-BBL-Client-Name": "BambuHandy", "X-BBL-Client-Version": "4.3.0",
		"X-BBL-Client-Release-Code": "40300", "X-BBL-OS-Type": "Android", "X-BBL-OS-Version": "14",
		"X-BBL-Device-Brand": "samsung", "X-BBL-Device-Model": "SM-G991B", "X-BBL-Language": "en-GB",
		"X-BBL-Device-ID": fmt.Sprintf("%x-%x-%x-%x-%x", device[:4], device[4:6], device[6:8], device[8:10], device[10:]),
	} {
		req.Header.Set(name, value)
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, errors.New("certificate request failed")
	}
	defer res.Body.Close()
	body, err := fetch.ReadAll(res.Body, 1<<20)
	if err != nil {
		return nil, errors.New("certificate reply could not be read")
	}
	var reply struct {
		Code *int            `json:"code"`
		Cert string          `json:"cert"`
		Key  string          `json:"key"`
		CRL  json.RawMessage `json:"crl"`
	}
	if err := json.Unmarshal(body, &reply); err != nil || res.StatusCode != http.StatusOK ||
		reply.Code == nil || *reply.Code != 0 || reply.Cert == "" || reply.Key == "" {
		code := "unknown"
		if reply.Code != nil {
			code = fmt.Sprint(*reply.Code)
		}
		return nil, fmt.Errorf("certificate service rejected provisioning (HTTP %d, code %s)", res.StatusCode, code)
	}
	key, err := privateKeyFromBlob(reply.Key)
	if err != nil {
		return nil, err
	}
	return assemble(reply.Cert, decodeCRL(reply.CRL), key, time.Now())
}

func decodeCRL(raw json.RawMessage) string {
	var list []string
	if json.Unmarshal(raw, &list) == nil {
		return strings.Join(list, "\n")
	}
	var single string
	_ = json.Unmarshal(raw, &single)
	return single
}

func parseCertificate(text string) (*x509.Certificate, error) {
	block, _ := pem.Decode([]byte(text))
	if block == nil {
		return nil, errors.New("certificate is not PEM")
	}
	return x509.ParseCertificate(block.Bytes)
}

// assemble proves that key belongs to cert before anything is stored.
func assemble(cert, crl string, key *rsa.PrivateKey, now time.Time) (*Credentials, error) {
	leaf, err := parseCertificate(cert)
	if err != nil {
		return nil, errors.New("invalid app certificate")
	}
	public, ok := leaf.PublicKey.(*rsa.PublicKey)
	if !ok {
		return nil, errors.New("app certificate is not RSA")
	}
	probe := sha256.Sum256([]byte("pipanda signing credential verification"))
	signature, err := rsa.SignPKCS1v15(nil, key, crypto.SHA256, probe[:])
	if err != nil || rsa.VerifyPKCS1v15(public, crypto.SHA256, probe[:], signature) != nil {
		return nil, errors.New("private key does not match certificate")
	}
	if now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) {
		return nil, errors.New("certificate is not currently valid")
	}
	if !strings.Contains(crl, "BEGIN X509 CRL") {
		return nil, errors.New("missing certificate revocation list")
	}
	if len(leaf.Issuer.Names) != 1 || leaf.Issuer.CommonName == "" {
		return nil, errors.New("unsupported certificate issuer")
	}
	serial := fmt.Sprintf("%x", leaf.SerialNumber)
	if len(serial)%2 != 0 {
		serial = "0" + serial
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	return &Credentials{
		Cert: cert, CRL: crl, CertID: serial + "CN=" + leaf.Issuer.CommonName,
		Key:       string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		NotBefore: leaf.NotBefore, NotAfter: leaf.NotAfter,
	}, nil
}
