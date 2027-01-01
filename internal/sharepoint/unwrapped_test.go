package sharepoint

import "testing"

// TestUnwrapped takes links as they come out of a mail in Outlook.
func TestUnwrapped(t *testing.T) {
	const link = "https://contoso.sharepoint.com/sites/finance/Shared%20Documents/Quarter%203/Plan.docx?d=w1&csf=1"
	const wrapped = "https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fcontoso.sharepoint.com%2Fsites%2Ffinance%2FShared%2520Documents%2FQuarter%25203%2FPlan.docx%3Fd%3Dw1%26csf%3D1&data=05%7C02%7Cminji%40contoso.com%7C&sdata=abc%3D&reserved=0"
	for raw, want := range map[string]string{
		wrapped:       link,
		" " + wrapped: link,
		link:          link,
		// Only an address can come out of it, and only out of that server.
		"https://eur01.safelinks.protection.outlook.com/?url=file%3A%2F%2F%2Fetc%2Fpasswd": "https://eur01.safelinks.protection.outlook.com/?url=file%3A%2F%2F%2Fetc%2Fpasswd",
		"https://eur01.safelinks.protection.outlook.com/":                                  "https://eur01.safelinks.protection.outlook.com/",
		"https://contoso.sharepoint.com/?url=https%3A%2F%2Fexample.com":                    "https://contoso.sharepoint.com/?url=https%3A%2F%2Fexample.com",
		"https://safelinks.protection.outlook.com.example.com/?url=https%3A%2F%2Fa.com":    "https://safelinks.protection.outlook.com.example.com/?url=https%3A%2F%2Fa.com",
		"finance/documents": "finance/documents",
	} {
		if got := Unwrapped(raw); got != want {
			t.Errorf("%s: %s, want %s", raw, got, want)
		}
	}
	l, err := ParseLibrary(wrapped)
	if err != nil || l.Host != "https://contoso.sharepoint.com" || l.Root != "/sites/finance/Shared Documents/Quarter 3/Plan.docx" {
		t.Errorf("%+v %v", l, err)
	}
	if host, err := ParseHost(wrapped); err != nil || host != "https://contoso.sharepoint.com" {
		t.Errorf("%s %v", host, err)
	}
	if u := SharedLink("https://eur01.safelinks.protection.outlook.com/?url=https%3A%2F%2Fcontoso.sharepoint.com%2F%3Aw%3A%2Fs%2Ffinance%2FEh0%3Fe%3D1"); u == nil || u.String() != "https://contoso.sharepoint.com/:w:/s/finance/Eh0?e=1" {
		t.Errorf("the link that SharePoint made for sharing: %v", u)
	}
}
