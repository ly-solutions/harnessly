package realtime

import (
	"strings"
	"testing"
)

func TestAssistantModeHasItsOwnPrompt(t *testing.T) {
	in := Instructions(ModeAssistant, "Чаты: «Лендинг» работает")
	for _, want := range []string{"coordinator of the person's agent chats", "You do no work yourself", "naming the chat",
		"The one rule above all", "Be truthful about work", "Чаты: «Лендинг» работает", "never beyond"} {
		if !strings.Contains(in, want) {
			t.Errorf("assistant instructions miss %q", want)
		}
	}
	if strings.Contains(in, "ears and mouth") {
		t.Error("the assistant is not the ears of one chat")
	}
	if agent := Instructions(ModeAgent, ""); strings.Contains(agent, "coordinator of the person's agent chats") {
		t.Error("the agent mode got the assistant's prompt")
	}
	if chat := Instructions(ModeChat, ""); strings.Contains(chat, "coordinator of the person's agent chats") {
		t.Error("the chat mode got the assistant's prompt")
	}
}

func TestAssistantModeHandsOver(t *testing.T) {
	s := keySession("gpt-realtime", "marin", ModeAssistant, Instructions(ModeAssistant, ""))
	if s["tools"] == nil || !strings.Contains(s["instructions"].(string), "hand_over") {
		t.Fatal("no hand-over tool")
	}
}
