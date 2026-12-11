package main

import (
	"errors"
	"testing"
)

func TestWorkerErrorHintPreservesServerDenial(t *testing.T) {
	for _, reason := range []string{
		"пароль привязан к другому устройству",
		"достигнут лимит устройств",
		"срок действия пароля истёк",
		"неверный пароль подключения",
	} {
		if hint := workerErrorHint(errors.New("FATAL_AUTH: " + reason)); hint != "" {
			t.Errorf("generic hint %q would obscure %q", hint, reason)
		}
	}
}
