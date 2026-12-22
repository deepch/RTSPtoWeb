package config

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
	"os"
)

// Bind the file format and version to the authenticated ciphertext.
const fileHeader = "RTSPtoWeb sealed v1\n"

func fileCipher() (cipher.AEAD, error) {
	encoded, set := os.LookupEnv("RTSPTOWEB_CONFIG_KEY")
	if !set {
		return nil, nil
	}
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("RTSPTOWEB_CONFIG_KEY must encode 32 random bytes in base64")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

// CheckFileKey validates the optional encryption key during a dry run.
func CheckFileKey() error {
	_, err := fileCipher()
	return err
}

// ProtectFile applies the same storage policy to bootstrap and later edits.
func ProtectFile(data []byte) ([]byte, error) {
	a, err := fileCipher()
	if err != nil {
		return nil, err
	}
	if a == nil {
		return data, nil
	}
	return a.Seal([]byte(fileHeader), nil, data, []byte(fileHeader)), nil
}

// ReadFile rejects plaintext in encrypted mode, including on settings updates.
func ReadFile(path string) ([]byte, error) {
	a, err := fileCipher()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	data, sealed := bytes.CutPrefix(raw, []byte(fileHeader))
	if a == nil && !sealed {
		return raw, nil
	}
	if a == nil || !sealed {
		return nil, errors.New("config file format does not match RTSPTOWEB_CONFIG_KEY setting")
	}
	plain, err := a.Open(nil, nil, data, []byte(fileHeader))
	if err != nil {
		return nil, errors.New("cannot authenticate encrypted config")
	}
	return plain, nil
}
