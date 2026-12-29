package selector

import "testing"

func TestResolveDropsTheDefaultPortOfTheEndpointScheme(t *testing.T) {
	inventory := []Repository{{Platform: "ghes", Host: "git.acme.test", Organization: "Core", Name: "API", ID: "1"}}
	for scheme, port := range map[string]string{"http": "80", "https": "443"} {
		endpoint := Endpoint{Platform: "ghes", URL: scheme + "://git.acme.test:" + port}
		result, err := Resolve([]string{"ghes://git.acme.test:" + port + "/Core/API"}, nil, inventory, endpoint)
		if err != nil || len(result.Units) != 1 {
			t.Errorf("%s: units = %d, err = %v, diags = %v", scheme, len(result.Units), err, result.Diagnostics)
		}
	}
}
