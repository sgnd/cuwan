// releasesig makes the cuwan release signing key and signs a release's
// checksums.txt with it. install.sh checks that signature before it
// installs anything.
//
//	go run ./scripts/releasesig new FILE        # a new key pair: the private key goes into FILE, the public key is printed
//	go run ./scripts/releasesig public FILE     # the public key of the private key in FILE
//	go run ./scripts/releasesig sign CHECKSUMS TAG [INSTALL_SH]   # write CHECKSUMS.sig (the release workflow runs this)
//
// A key is 32 bytes in base64 (standard, with padding): the private key is
// the Ed25519 seed. checksums.txt.sig holds one base64 signature per line;
// a release signed by two keys (while the key is changed) has two lines.
//
// sign reads the private key from RELEASE_SIGNING_KEY (one key per line;
// each key adds a signature), then checks the result with the public keys
// on the KEYS line of install.sh (INSTALL_SH, default install.sh), so a
// release is never published with a signature that install.sh refuses. The
// first line of CHECKSUMS must name TAG (`make dist` writes it), so the
// signature covers the version.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
)

// versionWord starts the first line of checksums.txt: "cuwan-release
// v0.1.0 2026-12-21", the tag and the day the release was made.
const versionWord = "cuwan-release"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "releasesig:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) >= 1 && args[0] == "sign" {
		switch len(args) {
		case 3:
			return sign(args[1], args[2], "install.sh")
		case 4:
			return sign(args[1], args[2], args[3])
		}
		return errors.New("usage: releasesig sign CHECKSUMS TAG [INSTALL_SH]")
	}
	if len(args) != 2 {
		return errors.New("usage: releasesig new FILE | public FILE | sign CHECKSUMS TAG [INSTALL_SH]")
	}
	switch args[0] {
	case "new":
		return newKeyFile(args[1])
	case "public":
		b, err := os.ReadFile(args[1])
		if err != nil {
			return err
		}
		pub, err := publicOf(string(b))
		if err != nil {
			return err
		}
		fmt.Println(pub)
		return nil
	}
	return fmt.Errorf("unknown command %q (new, public or sign)", args[0])
}

func newKeyFile(file string) error {
	pub, priv, err := newKey()
	if err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600) // never over an existing key
	if err != nil {
		return err
	}
	if _, err := f.WriteString(priv + "\n"); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Printf("private key: %s (keep it secret; it goes into the secret RELEASE_SIGNING_KEY of the environment release)\n", file)
	fmt.Printf("public key:  %s (it goes on the KEYS line of install.sh)\n", pub)
	return nil
}

func sign(checksums, tag, installSh string) error {
	keys := strings.Fields(os.Getenv("RELEASE_SIGNING_KEY"))
	if len(keys) == 0 {
		return errors.New("RELEASE_SIGNING_KEY is empty: add the private key as the secret RELEASE_SIGNING_KEY of the environment release")
	}
	sums, err := os.ReadFile(checksums)
	if err != nil {
		return err
	}
	if got, ok := version(sums); !ok || got != tag {
		return fmt.Errorf("the first line of %s must name %s, as `make dist VERSION=%s` writes it (%q); it names %q", checksums, tag, tag, strings.TrimSpace(versionLine(tag, "YYYY-MM-DD")), got)
	}
	script, err := os.ReadFile(installSh)
	if err != nil {
		return err
	}
	public, ok := keysOf(string(script))
	if !ok {
		return fmt.Errorf(`%s has no KEYS="..." line`, installSh)
	}
	if len(publicKeys(public)) == 0 {
		return fmt.Errorf(`the release key is not set yet: the KEYS="..." line of %s holds no public key, so install.sh would refuse every signed release; put the public key of RELEASE_SIGNING_KEY there (CONTRIBUTING.md, "The release signing key")`, installSh)
	}
	var sig strings.Builder
	for _, k := range keys {
		line, err := signLine(k, sums)
		if err != nil {
			return err
		}
		sig.WriteString(line)
	}
	if err := verify(sums, []byte(sig.String()), public); err != nil {
		return fmt.Errorf("install.sh would refuse this release: %w (is the public key of RELEASE_SIGNING_KEY on the KEYS line of %s?)", err, installSh)
	}
	return os.WriteFile(checksums+".sig", []byte(sig.String()), 0o644)
}

var keysLine = regexp.MustCompile(`(?m)^KEYS="([^"]*)"$`)

// keysOf is the list on the KEYS line of an install.sh.
func keysOf(script string) ([]string, bool) {
	m := keysLine.FindStringSubmatch(script)
	if m == nil {
		return nil, false
	}
	return strings.Fields(m[1]), true
}

// versionLine is the first line of checksums.txt for release tag, made on
// day (YYYY-MM-DD), with its line end.
func versionLine(tag, day string) string {
	return versionWord + " " + tag + " " + day + "\n"
}

// version is the tag that the first line of sums names.
func version(sums []byte) (string, bool) {
	first, _, _ := strings.Cut(string(sums), "\n")
	f := strings.Fields(first)
	if len(f) != 3 || f[0] != versionWord {
		return "", false
	}
	return f[1], true
}

var (
	errNoKeys       = errors.New("there is no valid public key to check with")
	errNotSigned    = errors.New("the signature file holds no signature")
	errBadSignature = errors.New("no signature matches a public key")
)

// publicKeys are the base64 Ed25519 public keys among keys; anything else
// is left out.
func publicKeys(keys []string) []ed25519.PublicKey {
	var pubs []ed25519.PublicKey
	for _, k := range keys {
		b, err := base64.StdEncoding.DecodeString(k)
		if err == nil && len(b) == ed25519.PublicKeySize {
			pubs = append(pubs, ed25519.PublicKey(b))
		}
	}
	return pubs
}

// verify checks that one line of sig is a signature of sums by one of keys.
// A key that is not a base64 Ed25519 key checks nothing.
func verify(sums, sig []byte, keys []string) error {
	pubs := publicKeys(keys)
	if len(pubs) == 0 {
		return errNoKeys
	}
	found := false
	for _, line := range strings.Split(string(sig), "\n") {
		s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(line))
		if err != nil || len(s) != ed25519.SignatureSize {
			continue
		}
		found = true
		for _, k := range pubs {
			if ed25519.Verify(k, sums, s) {
				return nil
			}
		}
	}
	if !found {
		return errNotSigned
	}
	return errBadSignature
}

// newKey makes a key pair: the public key (for install.sh) and the private
// key (for the environment secret), both base64.
func newKey() (public, private string, err error) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", "", err
	}
	return base64.StdEncoding.EncodeToString(pub), base64.StdEncoding.EncodeToString(priv.Seed()), nil
}

// publicOf is the public key of a private key.
func publicOf(private string) (string, error) {
	k, err := privateKey(private)
	if err != nil {
		return "", err
	}
	pub, _ := k.Public().(ed25519.PublicKey)
	return base64.StdEncoding.EncodeToString(pub), nil
}

// signLine is one line of checksums.txt.sig: the signature of sums by the
// private key, base64, with a line end.
func signLine(private string, sums []byte) (string, error) {
	k, err := privateKey(private)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(ed25519.Sign(k, sums)) + "\n", nil
}

func privateKey(private string) (ed25519.PrivateKey, error) {
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(private))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("the private key is not a base64 Ed25519 key (44 characters)")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}
