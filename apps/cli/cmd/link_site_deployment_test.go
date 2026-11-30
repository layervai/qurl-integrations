package main

import (
	"testing"

	"github.com/layervai/qurl-go/qurl"
)

func TestDefaultLinkSiteRequiresTheSelectedDeployment(t *testing.T) {
	t.Setenv(qurl.EnvDeploymentPath, "")
	settings := shippedShapeDeployment(t)
	settings.RelayAllowlist = []string{"requests.example.test"}
	settings.CRIDLink = &qurl.DeploymentCRIDLink{RelayURL: "https://requests.example.test", LinkOrigin: "https://links.sandbox.example.test"}
	profile := writeTestDeployment(t, settings)
	withoutLink := writeTestDeployment(t, shippedShapeDeployment(t))
	empty := func(string) (string, bool) { return "", false }
	for _, tc := range []struct {
		endpoint string
		lookup   func(string) (string, bool)
		want     string
	}{
		{"https://api.layerv.ai", empty, "https://qurl.link/qfixture"},
		{"https://api.sandbox.example.test", empty, ""},
		{"https://api.sandbox.example.test", withoutLink, ""},
		{"https://api.sandbox.example.test", profile, "https://links.sandbox.example.test/qfixture"},
	} {
		opts := &globalOpts{resolvedEndpoint: tc.endpoint, lookupEnv: tc.lookup}
		opts.applyLinkDefaults()
		if got := opts.resourceAddress("qfixture"); got != tc.want {
			t.Errorf("endpoint %s: resource address %q, want %q", tc.endpoint, got, tc.want)
		}
	}
}

func TestHomepageNamingWithoutEnvironmentIsDisabled(t *testing.T) {
	if (&globalOpts{}).deploymentHomepageName(&publishTarget{}, false) {
		t.Fatal("homepage naming enabled without an explicit environment")
	}
}
