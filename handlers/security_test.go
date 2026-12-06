package handlers

import "testing"

func TestStrictGmailValidation(t *testing.T) {
	valid := []string{"tanvir12@gmail.com", "abc@gmail.com", "user2026@gmail.com"}
	for _, e := range valid {
		if !isValidStrictGmail(e) {
			t.Fatalf("expected valid gmail %q", e)
		}
	}

	invalid := []string{
		"a+b@gmail.com",
		"first.last@gmail.com",
		"user_name@gmail.com",
		"user-1@gmail.com",
		"user@yahoo.com",
		"user@outlook.com",
		"ab@gmail.com",
		"space user@gmail.com",
	}
	for _, e := range invalid {
		if isValidStrictGmail(e) {
			t.Fatalf("expected invalid email %q to be rejected", e)
		}
	}
}

func TestBDPhoneValidation(t *testing.T) {
	valid := []string{"01712345678", "01899999999", "01300000001"}
	for _, p := range valid {
		if !isValidBDPhone(p) {
			t.Fatalf("expected valid BD phone %q", p)
		}
	}

	invalid := []string{"017123", "02712345678", "017123456789", "0171234567a", "+8801712345678"}
	for _, p := range invalid {
		if isValidBDPhone(p) {
			t.Fatalf("expected invalid phone %q to be rejected", p)
		}
	}
}

func TestSignedSessionCookie(t *testing.T) {
	signed := signUserID(42)
	uid, ok := verifySignedUserID(signed)
	if !ok || uid != 42 {
		t.Fatalf("expected valid signed cookie for 42, got uid=%d ok=%v", uid, ok)
	}

	tampered := []string{"1", "42", "42.deadbeef", "43" + signed[2:], ""}
	for _, c := range tampered {
		if _, ok := verifySignedUserID(c); ok {
			t.Fatalf("expected tampered/unsigned cookie %q to fail verification", c)
		}
	}
}
