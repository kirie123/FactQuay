package server

import (
	"net/http"
	"os"
	"os/exec"
	"testing"
)

func testBrowser(t *testing.T, url, token, analyst, sales string) {
	if os.Getenv("FQ_BROWSER_TEST") != "1" {
		t.Skip("set FQ_BROWSER_TEST=1 to enable")
	}
	resp, e := http.Get(url)
	check(e)
	resp.Body.Close()
	cmd := exec.Command("node", "../../tests/browser.cjs")
	cmd.Env = []string{"FQ_URL=" + url, "FQ_TOKEN=" + token, "FQ_ANALYST=" + analyst, "FQ_SALES=" + sales}
	for _, name := range []string{"Path", "PATH", "TEMP", "TMP", "SystemRoot", "LOCALAPPDATA", "USERPROFILE", "FQ_BROWSER"} {
		if val := os.Getenv(name); val != "" {
			cmd.Env = append(cmd.Env, name+"="+val)
		}
	}
	if out, e := cmd.CombinedOutput(); e != nil {
		t.Errorf("%s %s", out, e)
	}
}
