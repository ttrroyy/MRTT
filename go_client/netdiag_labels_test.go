package main

import (
	"os"
	"strings"
	"testing"
)

// MRTT has no WG mode: the legacy step is a direct DTLS handshake and must not tell users about WG.
func TestDiagLegacyStepSaysDirectDTLS(t *testing.T) {
	src, err := os.ReadFile("netdiag.go")
	if err != nil {
		t.Fatal(err)
	}
	text := string(src)
	if strings.Contains(text, "по WG") || strings.Contains(text, "(WG,") || strings.Contains(text, "на WG") {
		t.Fatal("diagnostics still mention WG")
	}
	if !strings.Contains(text, "Прямое подключение (DTLS, порт %d)…") {
		t.Fatal("legacy step label changed")
	}
}
