package domain

import "testing"

func TestPassword(t *testing.T) {
	encoded, err := HashPassword("example-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyPassword(encoded, "example-secure-password") {
		t.Fatal("password rejected")
	}
	if VerifyPassword(encoded, "another-password") {
		t.Fatal("wrong password accepted")
	}
	second, err := HashPassword("example-secure-password")
	if err != nil {
		t.Fatal(err)
	}
	if second == encoded {
		t.Fatal("salt reused")
	}
	if _, err = HashPassword("short"); err == nil {
		t.Fatal("weak password accepted")
	}
	for _, malformed := range []string{"", "$argon2id$v=19$m=999999999,t=2,p=1$a$b"} {
		if VerifyPassword(malformed, "example-secure-password") {
			t.Fatal("malformed hash accepted")
		}
	}
}
