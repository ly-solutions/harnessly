package imap

import (
	"strings"
	"testing"
)

func TestMailLineEndings(t *testing.T) {
	var b strings.Builder
	if _, err := mailLineEndings.WriteString(&b, "one\r\n<two> & три\n\n"); err != nil {
		t.Fatal(err)
	}
	if b.String() != "one\r\n<two> & три\r\n\r\n" {
		t.Fatal("changed the plain-text message")
	}
}
