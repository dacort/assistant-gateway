package github

import (
	"context"
	"strings"
	"testing"
)

func TestValidRepo(t *testing.T) {
	for repo, want := range map[string]bool{
		"dacort/assistant-gateway": true,
		"octo-org/repo.name_1":     true,
		"a/b":                      true,
		"dacort/..":                false,
		"dacort/.":                 false,
		"../octocat":               false,
		"dacort/x/../y":            false,
		"dacort":                   false,
		"dacort/x?y":               false,
		"dacort/x#y":               false,
		"dacort/x%2F..":            false,
		"-bad/x":                   false,
		"":                         false,
	} {
		if got := ValidRepo(repo); got != want {
			t.Errorf("ValidRepo(%q) = %v, want %v", repo, got, want)
		}
	}
}

func TestReadFileRejectsTraversal(t *testing.T) {
	c := New("token")
	c.base = "http://127.0.0.1:1" // never reached
	for _, p := range []string{"../../../other/repo/contents/x", "a/../../b", "./x", `a\..\b`} {
		_, err := c.ReadFile(context.Background(), "dacort/x", p, "", 1, 10)
		if err == nil || !strings.Contains(err.Error(), "invalid path") {
			t.Errorf("ReadFile(%q): %v, want invalid path", p, err)
		}
	}
}
