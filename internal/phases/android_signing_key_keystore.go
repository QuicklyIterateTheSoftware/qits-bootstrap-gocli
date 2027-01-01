package phases

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"strings"
	"time"
	"unicode/utf16"

	"software.sslmate.com/src/go-pkcs12"
)

// Android signing keystore generation (qits-2406), matching qits-release-service's
// internal/signingkeys/keystore.go and friendlyname.go: RSA 4096, self-signed SHA256withRSA
// certificate for CN=qits, O=<domain>, valid for 50 years, encoded with go-pkcs12's Modern encoder
// under the friendlyName/alias qits-release, with a random 32-byte base64url password.

const (
	androidSigningKeyBits          = 4096
	androidSigningKeyValidityYears = 50
	androidSigningKeyAlias         = "qits-release"
)

type generatedAndroidKeystore struct {
	PKCS12      []byte
	Password    string
	Fingerprint string
}

func generateAndroidSigningKey(domain string, bits int, now time.Time) (generatedAndroidKeystore, error) {
	key, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return generatedAndroidKeystore{}, err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 127))
	if err != nil {
		return generatedAndroidKeystore{}, err
	}
	subject := pkix.Name{CommonName: "qits"}
	if domain != "" {
		subject.Organization = []string{domain}
	}
	from := now.UTC().Truncate(time.Second)
	tmpl := &x509.Certificate{
		SerialNumber:       serial.Add(serial, big.NewInt(1)),
		Subject:            subject,
		Issuer:             subject,
		NotBefore:          from,
		NotAfter:           from.AddDate(androidSigningKeyValidityYears, 0, 0),
		SignatureAlgorithm: x509.SHA256WithRSA,
		KeyUsage:           x509.KeyUsageDigitalSignature,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		return generatedAndroidKeystore{}, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return generatedAndroidKeystore{}, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return generatedAndroidKeystore{}, err
	}
	password := base64.RawURLEncoding.EncodeToString(secret)
	pfx, err := pkcs12.Modern.Encode(key, cert, nil, password)
	if err != nil {
		return generatedAndroidKeystore{}, err
	}
	// keytool and apksigner read this friendlyName as the alias (`--ks-key-alias qits-release`).
	if pfx, err = namePKCS12Key(pfx, password, androidSigningKeyAlias); err != nil {
		return generatedAndroidKeystore{}, err
	}
	return generatedAndroidKeystore{
		PKCS12:      pfx,
		Password:    password,
		Fingerprint: androidCertificateFingerprint(cert.Raw),
	}, nil
}

// androidCertificateFingerprint is the SHA-256 of a DER certificate, uppercase hex in pairs joined
// by colons, as `apksigner verify --print-certs` and `keytool -list` print it.
func androidCertificateFingerprint(der []byte) string {
	sum := sha256.Sum256(der)
	h := strings.ToUpper(hex.EncodeToString(sum[:]))
	pairs := make([]string, 0, len(sum))
	for i := 0; i < len(h); i += 2 {
		pairs = append(pairs, h[i:i+2])
	}
	return strings.Join(pairs, ":")
}

// go-pkcs12 names no key: its Encoder sets a key bag's localKeyId and no friendlyName, and Java's
// PKCS12KeyStore (keytool, apksigner) then calls the key "1". namePKCS12Key adds the friendlyName
// attribute to the key bag of a keystore go-pkcs12's Modern encoder wrote, and computes its MAC
// anew. The key bag sits in the keystore's plain SafeContents (the key itself is shrouded inside
// it), so nothing is decrypted: only the attribute is added and the HMAC-SHA-256 recomputed (RFC
// 7292, appendix B, for its key).

var (
	pkcs12OIDData           = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	pkcs12OIDShroudedKeyBag = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 10, 1, 2}
	pkcs12OIDFriendlyName   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 9, 20}
	pkcs12OIDSHA256         = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 2, 1}
	errUnexpectedPKCS12     = errors.New("android signing key: the keystore is not as go-pkcs12's Modern encoder writes it")
)

type (
	pkcs12PfxPdu struct {
		Version  int
		AuthSafe pkcs12ContentInfo
		MacData  pkcs12MacData `asn1:"optional"`
	}
	pkcs12ContentInfo struct {
		ContentType asn1.ObjectIdentifier
		Content     asn1.RawValue `asn1:"tag:0,explicit,optional"`
	}
	pkcs12MacData struct {
		Mac        pkcs12DigestInfo
		MacSalt    []byte
		Iterations int `asn1:"optional,default:1"`
	}
	pkcs12DigestInfo struct {
		Algorithm pkix.AlgorithmIdentifier
		Digest    []byte
	}
	pkcs12SafeBag struct {
		ID         asn1.ObjectIdentifier
		Value      asn1.RawValue     `asn1:"tag:0,explicit"`
		Attributes []pkcs12Attribute `asn1:"set,optional"`
	}
	pkcs12Attribute struct {
		ID    asn1.ObjectIdentifier
		Value asn1.RawValue `asn1:"set"`
	}
)

func namePKCS12Key(pfx []byte, password, name string) ([]byte, error) {
	var p pkcs12PfxPdu
	if err := pkcs12Unmarshal(pfx, &p); err != nil {
		return nil, err
	}
	if !p.AuthSafe.ContentType.Equal(pkcs12OIDData) || !p.MacData.Mac.Algorithm.Algorithm.Equal(pkcs12OIDSHA256) {
		return nil, errUnexpectedPKCS12
	}
	var safeBytes []byte
	if err := pkcs12Unmarshal(p.AuthSafe.Content.Bytes, &safeBytes); err != nil {
		return nil, err
	}
	var safe []pkcs12ContentInfo
	if err := pkcs12Unmarshal(safeBytes, &safe); err != nil {
		return nil, err
	}
	named := 0
	for i, ci := range safe {
		if !ci.ContentType.Equal(pkcs12OIDData) {
			continue
		}
		var contents []byte
		if err := pkcs12Unmarshal(ci.Content.Bytes, &contents); err != nil {
			return nil, err
		}
		var bags []pkcs12SafeBag
		if err := pkcs12Unmarshal(contents, &bags); err != nil {
			return nil, err
		}
		for j := range bags {
			if !bags[j].ID.Equal(pkcs12OIDShroudedKeyBag) {
				continue
			}
			attr, err := pkcs12FriendlyName(name)
			if err != nil {
				return nil, err
			}
			bags[j].Attributes = append(bags[j].Attributes, attr)
			named++
		}
		renamed, err := asn1.Marshal(bags)
		if err != nil {
			return nil, err
		}
		if safe[i].Content, err = pkcs12ExplicitOctets(renamed); err != nil {
			return nil, err
		}
	}
	if named != 1 {
		return nil, errUnexpectedPKCS12
	}
	safeBytes, err := asn1.Marshal(safe)
	if err != nil {
		return nil, err
	}
	if p.AuthSafe.Content, err = pkcs12ExplicitOctets(safeBytes); err != nil {
		return nil, err
	}
	iterations := p.MacData.Iterations
	if iterations < 1 {
		iterations = 1
	}
	mac := hmac.New(sha256.New, pkcs12KDF(pkcs12BMPPassword(password), p.MacData.MacSalt, 3, iterations, sha256.Size))
	mac.Write(safeBytes)
	p.MacData.Mac.Digest = mac.Sum(nil)
	return asn1.Marshal(p)
}

func pkcs12Unmarshal(in []byte, out any) error {
	rest, err := asn1.Unmarshal(in, out)
	if err == nil && len(rest) != 0 {
		err = errUnexpectedPKCS12
	}
	if err != nil {
		return fmt.Errorf("android signing key: reading the keystore: %w", err)
	}
	return nil
}

func pkcs12ExplicitOctets(content []byte) (asn1.RawValue, error) {
	octets, err := asn1.Marshal(content)
	if err != nil {
		return asn1.RawValue{}, err
	}
	return asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: octets}, nil
}

func pkcs12FriendlyName(name string) (pkcs12Attribute, error) {
	bmp, err := asn1.Marshal(asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagBMPString, Bytes: pkcs12UTF16BE(name)})
	if err != nil {
		return pkcs12Attribute{}, err
	}
	return pkcs12Attribute{
		ID:    pkcs12OIDFriendlyName,
		Value: asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true, Bytes: bmp},
	}, nil
}

func pkcs12UTF16BE(s string) []byte {
	var out []byte
	for _, r := range utf16.Encode([]rune(s)) {
		out = append(out, byte(r>>8), byte(r))
	}
	return out
}

func pkcs12BMPPassword(password string) []byte {
	return append(pkcs12UTF16BE(password), 0, 0)
}

func pkcs12KDF(password, salt []byte, id byte, iterations, size int) []byte {
	const v = 64
	fill := func(b []byte) []byte {
		if len(b) == 0 {
			return nil
		}
		out := make([]byte, v*((len(b)+v-1)/v))
		for i := range out {
			out[i] = b[i%len(b)]
		}
		return out
	}
	d := bytes.Repeat([]byte{id}, v)
	in := append(fill(salt), fill(password)...)
	var out []byte
	for len(out) < size {
		h := sha256.New()
		h.Write(d)
		h.Write(in)
		a := h.Sum(nil)
		for range iterations - 1 {
			s := sha256.Sum256(a)
			a = s[:]
		}
		out = append(out, a...)
		if len(out) >= size {
			break
		}
		b := fill(a)
		for k := 0; k < len(in); k += v {
			carry := 1
			for x := v - 1; x >= 0; x-- {
				s := int(in[k+x]) + int(b[x]) + carry
				in[k+x], carry = byte(s), s>>8
			}
		}
	}
	return out[:size]
}
