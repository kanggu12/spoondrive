package explorer

import "testing"

func TestInside(t *testing.T) {
	const root = `\\wsl.localhost\Ubuntu\home\minji\SharePoint`
	for _, one := range []struct {
		window, rest string
		is           bool
	}{
		{root, "", true},
		{root + `\Finance\Documents\3분기 보고`, "Finance/Documents/3분기 보고", true},
		{`\\wsl$\ubuntu\home\minji\SharePoint\Finance`, "Finance", true},
		{`\\WSL.LOCALHOST\Ubuntu\home\minji\SharePoint\`, "", true},
		{`\\wsl.localhost\Ubuntu\home\minji`, "", false},
		{`\\wsl.localhost\Ubuntu\home\minji\SharePoint 2`, "", false},
		{`\\wsl.localhost\Ubuntu\home\minji\sharepoint\Finance`, "", false},
		{`\\wsl.localhost\Debian\home\minji\SharePoint`, "", false},
		{`\\server\Ubuntu\home\minji\SharePoint`, "", false},
		{`C:\Users`, "", false}, {`\\`, "", false}, {"", "", false},
	} {
		if rest, is := Inside(root, one.window); rest != one.rest || is != one.is {
			t.Errorf("%s: %q %v", one.window, rest, is)
		}
	}
}
