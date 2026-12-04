// Package keys loads the RSA private key auth-service signs tokens with.
package keys

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Load reads a PEM private key (PKCS#8 or PKCS#1) from path. If the file does
// not exist and generate is true, it creates a new 2048-bit key there.
//
// Generating is for local development only. In a real deployment the key comes
// from a secrets manager, generate is false, and a missing key is a startup error.
// Every replica must load the same key, or tokens signed by one replica fail on
// a gateway that cached only the other replica's key.
func Load(path string, generate bool) (key *rsa.PrivateKey, generated bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) && generate {
		key, err = create(path)
		return key, err == nil, err
	}
	if err != nil {
		return nil, false, fmt.Errorf("read private key: %w", err)
	}
	key, err = Parse(data)
	return key, false, err
}

// Parse decodes a PEM-encoded RSA private key.
func Parse(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("private key: no PEM block found")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "PRIVATE KEY":
		k, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS#8 key: %w", err)
		}
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("private key is not RSA")
		}
		key = rk
	case "RSA PRIVATE KEY":
		k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse PKCS#1 key: %w", err)
		}
		key = k
	default:
		return nil, fmt.Errorf("unsupported PEM block %q", block.Type)
	}
	if key.N.BitLen() < 2048 {
		return nil, errors.New("rsa key must be at least 2048 bits")
	}
	return key, nil
}

func create(path string) (*rsa.PrivateKey, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, fmt.Errorf("generate key: %w", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("create key dir: %w", err)
	}
	// O_EXCL: if two processes race, one fails instead of both writing different keys.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("write private key: %w", err)
	}
	defer f.Close()
	if err := pem.Encode(f, &pem.Block{Type: "PRIVATE KEY", Bytes: der}); err != nil {
		return nil, fmt.Errorf("write private key: %w", err)
	}
	return key, nil
}
