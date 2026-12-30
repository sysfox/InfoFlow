package storage

import (
	"strings"
	"testing"
	"time"
)

func TestClassifyAttachmentAndSafeHeaders(t *testing.T) {
	cases := []struct {
		name         string
		contentType  string
		ext          string
		wantCategory string
		wantSafeCT   string
		wantDisp     string
	}{
		{"png image", "image/png", ".png", CategoryImages, "image/png", "inline"},
		{"jpeg uppercase", "IMAGE/JPEG; charset=binary", ".JPG", CategoryImages, "image/jpeg", "inline"},
		{"svg forced other", "image/svg+xml", ".svg", CategoryOther, "application/octet-stream", "attachment"},
		{"svg ext with fake png", "image/png", ".svg", CategoryOther, "application/octet-stream", "attachment"},
		{"html forced other", "text/html", ".html", CategoryOther, "application/octet-stream", "attachment"},
		{"xhtml forced other", "application/xhtml+xml", ".xhtml", CategoryOther, "application/octet-stream", "attachment"},
		{"xml forced other", "application/xml", ".xml", CategoryOther, "application/octet-stream", "attachment"},
		{"pdf doc", "application/pdf", ".pdf", CategoryDocs, "application/pdf", "attachment"},
		{"markdown ext", "application/octet-stream", ".md", CategoryDocs, "application/octet-stream", "attachment"},
		{"docx mime", "application/vnd.openxmlformats-officedocument.wordprocessingml.document", ".docx", CategoryDocs, "application/vnd.openxmlformats-officedocument.wordprocessingml.document", "attachment"},
		{"3mf model", "application/octet-stream", ".3mf", CategoryModels, "application/octet-stream", "attachment"},
		{"stl model", "model/stl", ".stl", CategoryModels, "model/stl", "attachment"},
		{"zip archive", "application/zip", ".zip", CategoryArchives, "application/zip", "attachment"},
		{"tgz archive", "application/octet-stream", ".tgz", CategoryArchives, "application/octet-stream", "attachment"},
		{"unknown bin", "application/octet-stream", ".bin", CategoryOther, "application/octet-stream", "attachment"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyAttachment(tc.contentType, tc.ext); got != tc.wantCategory {
				t.Errorf("ClassifyAttachment(%q, %q) = %q, want %q", tc.contentType, tc.ext, got, tc.wantCategory)
			}
			safeCT, safeCD := SafeAttachmentHeaders(tc.contentType, tc.ext, "sample"+tc.ext)
			if safeCT != tc.wantSafeCT {
				t.Errorf("SafeAttachmentHeaders CT = %q, want %q", safeCT, tc.wantSafeCT)
			}
			if !strings.HasPrefix(safeCD, tc.wantDisp) {
				t.Errorf("SafeAttachmentHeaders CD = %q, want prefix %q", safeCD, tc.wantDisp)
			}
		})
	}
}

func TestNormalizePrefix(t *testing.T) {
	valid := map[string]string{
		"":              "",
		"   ":           "",
		"/":             "",
		"prod":          "prod",
		"/prod/v1/":     "prod/v1",
		"staging-1_2.3": "staging-1_2.3",
	}
	for in, want := range valid {
		got, err := NormalizePrefix(in)
		if err != nil {
			t.Errorf("NormalizePrefix(%q) unexpected error: %v", in, err)
		}
		if got != want {
			t.Errorf("NormalizePrefix(%q) = %q, want %q", in, got, want)
		}
	}

	invalid := []string{
		"../etc",
		"prod/../dev",
		"prod//dev",
		"prod\\dev",
		"prod/./dev",
		"prod/bad space",
		"prod/\x00x",
		"business/中",
	}
	for _, in := range invalid {
		if _, err := NormalizePrefix(in); err == nil {
			t.Errorf("NormalizePrefix(%q) expected error, got nil", in)
		}
	}
}

func TestBuildKeyLayoutNoBusinessPrefix(t *testing.T) {
	wsID := "11111111-1111-1111-1111-111111111111"
	objID := "22222222-2222-2222-2222-222222222222"
	ts := time.Date(2026, 12, 30, 8, 0, 0, 0, time.UTC)

	attKey, err := BuildKey("", KeySpec{
		Domain:    DomainAttachments,
		Kind:      CategoryImages,
		ScopeID:   strings.ToUpper(wsID),
		CreatedAt: ts,
		ObjectID:  objID,
		Ext:       ".png",
	})
	if err != nil {
		t.Fatalf("BuildKey attachment: %v", err)
	}
	wantAtt := "attachments/images/" + wsID + "/2026/12/" + objID + ".png"
	if attKey != wantAtt {
		t.Fatalf("got %q, want %q", attKey, wantAtt)
	}
	if strings.Contains(attKey, "business/") {
		t.Fatalf("key must not contain business/ segment: %q", attKey)
	}

	bundleKey, err := BuildKey("prod/", KeySpec{
		Domain:    DomainCompute,
		Kind:      "bundles",
		ScopeID:   wsID,
		CreatedAt: ts,
		ObjectID:  objID,
		Ext:       ".tar.gz",
	})
	if err != nil {
		t.Fatalf("BuildKey bundle: %v", err)
	}
	wantBundle := "prod/compute/bundles/" + wsID + "/2026/12/" + objID + ".tar.gz"
	if bundleKey != wantBundle {
		t.Fatalf("got %q, want %q", bundleKey, wantBundle)
	}

	outputKey, err := BuildKey("prod", KeySpec{
		Domain:    DomainCompute,
		Kind:      "outputs",
		ScopeID:   wsID,
		CreatedAt: ts,
		ObjectID:  objID,
		RelPath:   "models/best.pt",
	})
	if err != nil {
		t.Fatalf("BuildKey output: %v", err)
	}
	wantOutput := "prod/compute/outputs/" + wsID + "/2026/12/" + objID + "/models/best.pt"
	if outputKey != wantOutput {
		t.Fatalf("got %q, want %q", outputKey, wantOutput)
	}
}

func TestValidateRelPathRejectsTraversal(t *testing.T) {
	bad := []string{
		"",
		"/leading/slash",
		"trailing/slash/",
		"../secret",
		"a/../../b",
		"a//b",
		"a/./b",
		"a\\b",
		"C:/Windows/win.ini",
		"bad\x00file",
		"line\nbreak",
	}
	for _, p := range bad {
		if _, err := ValidateRelPath(p); err == nil {
			t.Errorf("ValidateRelPath(%q) expected error, got nil", p)
		}
	}
	good := []string{
		"file.txt",
		"sub/dir/结果 文件.csv",
		"models/best-epoch_1.pt",
	}
	for _, p := range good {
		if got, err := ValidateRelPath(p); err != nil || got != p {
			t.Errorf("ValidateRelPath(%q) = (%q, %v), want (%q, nil)", p, got, err, p)
		}
	}
}
