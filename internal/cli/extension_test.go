package cli

import (
	"reflect"
	"testing"

	"github.com/kanggu12/spoondrive/internal/extension"
)

// TestRefusal goes through what can go wrong after a press on the button, and looks at what somebody can press then.
func TestRefusal(t *testing.T) {
	for name, c := range map[string]struct {
		why     told
		command string
		want    extension.Answer
	}{
		"it is not on": {told{Error: "that library is not on", Try: "spoondrive on 'https://contoso.sharepoint.com/x'"}, "open",
			extension.Answer{Title: "That library is not on", Choices: []extension.Choice{{Label: "Turn it on", Do: "on"}}}},
		"several libraries": {told{Error: "that is a site, and it has 2 libraries", More: []string{"Finance/Documents", "Finance/Reports"}, Try: "spoondrive on Finance/Documents"}, "on",
			extension.Answer{Title: "That is a site, and it has 2 libraries", Choices: []extension.Choice{{Label: "Finance/Documents", Do: "on", For: "Finance/Documents"}, {Label: "Finance/Reports", Do: "on", For: "Finance/Reports"}}}},
		"libraries that the list does not have": {told{Error: "that is a site, and it has 2 libraries", More: []string{"Audit/Documents", "Audit/Plans"}, Try: "spoondrive on Audit/Documents",
			Addresses: []string{"https://contoso.sharepoint.com/sites/audit/Shared%20Documents", "https://contoso.sharepoint.com/sites/audit/Plans"}}, "on",
			extension.Answer{Title: "That is a site, and it has 2 libraries", Choices: []extension.Choice{{Label: "Audit/Documents", Do: "on", For: "https://contoso.sharepoint.com/sites/audit/Shared%20Documents"}, {Label: "Audit/Plans", Do: "on", For: "https://contoso.sharepoint.com/sites/audit/Plans"}}}},
		"a name with a dot": {told{Error: `there is no "01. Plan/Dr. Kim.docx" in Finance/Documents`, Try: "spoondrive find 'Dr. Kim.docx'"}, "open",
			extension.Answer{Title: `There is no "01. Plan/Dr. Kim.docx" in Finance/Documents`}},
		"a path with a dot": {told{Error: "there is no folder that you can open at /sites/finance/Shared Documents/01. Plan", Try: "spoondrive ls"}, "on",
			extension.Answer{Title: "There is no folder that you can open at /sites/finance/Shared Documents/01. Plan"}},
		"a name outside ASCII": {told{Error: "éducation/문서 is on, but the drive did not start: no room", Try: "spoondrive doctor"}, "on",
			extension.Answer{Title: "Éducation/문서 is on, but the drive did not start: no room", Command: "spoondrive doctor"}},
		"another one": {told{Error: "서울 사무소/문서 is on, but the drive did not start: no room", Try: "spoondrive doctor"}, "on",
			extension.Answer{Title: "서울 사무소/문서 is on, but the drive did not start: no room", Command: "spoondrive doctor"}},
		"signed out": {told{Error: "nobody is signed in to contoso.sharepoint.com", Kind: "sign-in", Try: "spoondrive login contoso"}, "on",
			extension.Answer{Title: "Nobody is signed in to contoso.sharepoint.com", Choices: []extension.Choice{{Label: "Sign in", Do: "login", For: "https://contoso.sharepoint.com/x"}}}},
		"signed out since": {told{Error: "the sign-in has ended", Kind: "sign-in", Try: "spoondrive login contoso"}, "open",
			extension.Answer{Title: "The sign-in has ended", Choices: []extension.Choice{{Label: "Sign in", Do: "login"}}}},
		"nothing is on": {told{Error: "no library is on", Try: "spoondrive on"}, "open",
			extension.Answer{Title: "No library is on", Choices: []extension.Choice{{Label: "Turn it on", Do: "on"}}}},
		"nothing there": {told{Error: "the link leads to nothing that you can open: not found", Try: "spoondrive ls"}, "open",
			extension.Answer{Title: "The link leads to nothing that you can open: not found"}},
		"no network": {told{Error: "SharePoint does not answer. What you have read before still opens", Try: "spoondrive doctor"}, "open",
			extension.Answer{Title: "SharePoint does not answer", Text: "What you have read before still opens", Command: "spoondrive doctor"}},
	} {
		if got := refusal(c.why, c.command, "https://contoso.sharepoint.com/x"); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", name, got, c.want)
		}
	}
}
