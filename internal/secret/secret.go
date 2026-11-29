package secret

import (
	"os"

	"github.com/pkg/errors"
)

// GetSecret retrieves secret's value from plaintext or filename if defined
func GetSecret(plaintext, filename string) (string, error) {
	if plaintext != "" {
		return plaintext, nil
	} else if filename != "" {
		b, err := os.ReadFile(filename)
		if err != nil {
			return "", err
		}
		if len(b) == 0 {
			return "", errors.Errorf("secret file %s is empty", filename)
		}
		return string(b), nil
	}
	return "", nil
}
