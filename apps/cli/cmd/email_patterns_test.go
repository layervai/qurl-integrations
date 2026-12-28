package main

import "testing"

func TestEmailPatterns(t *testing.T) {
	d, list, err := parseEmailPatterns("*@layerv.ai, *@opennhp.org, Guest@example.com")
	if err != nil || d != "layerv.ai" || len(list) != 2 || list[0] != "@opennhp.org" || list[1] != "Guest@example.com" {
		t.Fatalf("%q %v %v", d, list, err)
	}
	for _, bad := range []string{"*@example.org,", "*@example.org,*@example.org", "*@*.org", "*@example.org,@evil.org", "a@example.org,b@example.org"} {
		if _, _, err := parseEmailPatterns(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}
