package main

import "testing"

func TestNotebookReopensImmediatelyAfterClosing(t *testing.T) {
	n := notebookLauncher{id: "yomi-document"}
	closed := "LastOpen=\n"
	opened := "LastOpen=yomi-document\n"
	if n.observe(opened) || n.observe(closed) || !n.observe(opened) || n.observe(opened) {
		t.Fatal("launcher should trigger once per document opening")
	}
	if n.observe(closed) || !n.observe(opened) {
		t.Fatal("closing and reopening the launcher document should trigger immediately")
	}
}

func TestReturnHomeOnlyClearsYomiDocument(t *testing.T) {
	settings := "[General]\r\nLastOpen=yomi-document\r\nOtherSetting=preserved\r\n"
	got, changed := closeDocument(settings, "yomi-document")
	if !changed || got != "[General]\r\nLastOpen=\r\nOtherSetting=preserved\r\n" {
		t.Fatalf("unexpected state after closing Yomi: %q", got)
	}
	if got, changed := closeDocument(settings, "other-document"); changed || got != settings {
		t.Fatal("another document must remain open")
	}
}
