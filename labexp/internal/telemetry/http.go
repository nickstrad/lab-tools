package telemetry

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"time"
)

const maxOTLPResponseBytes = 64 << 10

func newOTELHTTPClient(scheme string, timeout time.Duration) (*http.Client, error) {
	transport := http.DefaultTransport
	if scheme == "https" {
		tlsConfig, err := otlpTLSConfig()
		if err != nil {
			return nil, err
		}
		if tlsConfig != nil {
			base, ok := transport.(*http.Transport)
			if !ok {
				return nil, fmt.Errorf("%w: custom OTLP TLS settings require an HTTP transport", ErrInvalidConfig)
			}
			cloned := base.Clone()
			cloned.TLSClientConfig = tlsConfig
			transport = cloned
		}
	}
	return &http.Client{
		Timeout:   timeout,
		Transport: limitedOTLPTransport{transport},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}, nil
}

// Preserve the SDK's certificate environment settings when supplying our own
// HTTP client. Signal-specific values take precedence over general OTLP values.
func otlpTLSConfig() (*tls.Config, error) {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	for _, prefix := range []string{"OTEL_EXPORTER_OTLP_", "OTEL_EXPORTER_OTLP_METRICS_"} {
		if path := os.Getenv(prefix + "CERTIFICATE"); path != "" {
			pem, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("%w: read %sCERTIFICATE: %v", ErrInvalidConfig, prefix, err)
			}
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM(pem) {
				return nil, fmt.Errorf("%w: %sCERTIFICATE has no PEM certificates", ErrInvalidConfig, prefix)
			}
		}
		certPath, keyPath := os.Getenv(prefix+"CLIENT_CERTIFICATE"), os.Getenv(prefix+"CLIENT_KEY")
		if certPath == "" && keyPath == "" {
			continue
		}
		cert, err := tls.LoadX509KeyPair(certPath, keyPath)
		if err != nil {
			return nil, fmt.Errorf("%w: load %s client certificate: %v", ErrInvalidConfig, prefix, err)
		}
		cfg.Certificates = []tls.Certificate{cert}
	}
	if cfg.RootCAs == nil && len(cfg.Certificates) == 0 {
		return nil, nil
	}
	return cfg, nil
}

type limitedOTLPTransport struct {
	base http.RoundTripper
}

func (t limitedOTLPTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		resp.Header.Del("Location")
		resp.Status = strconv.Itoa(resp.StatusCode) + " " + http.StatusText(resp.StatusCode)
		resp.ContentLength = 0
		resp.Body = http.NoBody
		return resp, nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxOTLPResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxOTLPResponseBytes {
		return nil, fmt.Errorf("OTLP response exceeds %d bytes", maxOTLPResponseBytes)
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return resp, nil
}
