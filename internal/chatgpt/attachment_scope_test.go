package chatgpt

import "testing"

func TestAttachmentScope(t *testing.T) {
	c := openChats(t.TempDir())
	chat, file := newKey(), newKey()
	if err := c.keepFile(chat, file, []byte("test")); err != nil {
		t.Fatal(err)
	}
	if b, err := c.readAttachment(chat, file); err != nil || string(b) != "test" {
		t.Fatalf("attachment: %v", err)
	}
	if _, err := c.readAttachment(chat, "../"+chat+"/"+file); err == nil {
		t.Fatal("non-local name")
	}
}
