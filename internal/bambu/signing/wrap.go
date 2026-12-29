package signing

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/binary"
	"math/big"
)

// WrapKey encodes a key the way Bambu's certificate service does. Only the
// simulated cloud needs it.
func WrapKey(key *rsa.PrivateKey) string {
	key.Precompute()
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
