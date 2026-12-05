package main

import (
	"crypto/tls"
	"fmt"
	"log"
	"os"
	"sync"
	"time"
)

// certCheckEvery is how often a handshake looks at the certificate files.
const certCheckEvery = time.Minute

// certReloader is tls.Config.GetCertificate for a key pair that changes on
// disk. An ACME client (Caddy, certbot) renews the certificate every few
// weeks and the new files are picked up at the next check. A pair that does
// not load keeps the previous one, so a half-written renewal cannot take the
// server down.
type certReloader struct {
	certFile, keyFile string

	mu      sync.Mutex
	cert    *tls.Certificate
	loaded  time.Time // modification time of the loaded pair
	checked time.Time // last look at the files
	logged  string    // last problem logged, to log it once
}

func newCertReloader(certFile, keyFile string) (*certReloader, error) {
	r := &certReloader{certFile: certFile, keyFile: keyFile}
	mtime, err := r.pairMtime()
	if err != nil {
		return nil, err
	}
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("load TLS keypair: %w", err)
	}
	r.cert, r.loaded = &cert, mtime
	return r, nil
}

// GetCertificate returns the current pair, reloading it first when the files
// no longer have the modification time the pair was loaded from.
func (r *certReloader) GetCertificate(*tls.ClientHelloInfo) (*tls.Certificate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if time.Since(r.checked) < certCheckEvery {
		return r.cert, nil
	}
	r.checked = time.Now()
	mtime, err := r.pairMtime()
	if err == nil && !mtime.Equal(r.loaded) {
		var cert tls.Certificate
		if cert, err = tls.LoadX509KeyPair(r.certFile, r.keyFile); err == nil {
			r.cert, r.loaded = &cert, mtime
			log.Printf("reloaded server certificate %s", r.certFile)
		}
	}
	if err != nil {
		r.logOnce("server certificate %s: %v (keeping the loaded pair)", r.certFile, err)
	}
	return r.cert, nil
}

// pairMtime is the later modification time of the two files.
func (r *certReloader) pairMtime() (time.Time, error) {
	var latest time.Time
	for _, p := range []string{r.certFile, r.keyFile} {
		st, err := os.Stat(p)
		if err != nil {
			return time.Time{}, err
		}
		if st.ModTime().After(latest) {
			latest = st.ModTime()
		}
	}
	return latest, nil
}

func (r *certReloader) logOnce(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	if msg == r.logged {
		return
	}
	r.logged = msg
	log.Print(msg)
}
