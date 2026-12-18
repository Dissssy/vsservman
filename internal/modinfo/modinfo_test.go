package modinfo

import "testing"

func TestParseLenient(t *testing.T) {
	raw := []byte("\ufeff{\n" +
		"  // a comment\n" +
		"  \"Type\": \"code\", /* block */\n" +
		"  \"ModID\": \"CarryOn\",\n" +
		"  \"website\": \"https://x.y/a//b\",\n" +
		"  \"Dependencies\": { \"game\": \"1.22.0\", \"CarryOnLib\": \"1.0.0-rc.1\", },\n" +
		"}")
	info, err := Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if info.ModID != "carryon" || info.Type != "code" {
		t.Fatalf("got %+v", info)
	}
	deps := info.ModDeps()
	if len(deps) != 1 || deps["carryonlib"] != "1.0.0-rc.1" {
		t.Fatalf("deps %+v", deps)
	}
}
