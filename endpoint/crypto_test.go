/*
Copyright 2017 The Kubernetes Authors.

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package endpoint

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"testing"

	"crypto/rand"

	"github.com/stretchr/testify/require"
)

type faultyReader struct{}

func TestEncrypt(t *testing.T) {
	// Verify that nil nonce is rejected
	aesKey := []byte("s%zF`.*'5`9.AhI2!B,.~hmbs^.*TL?;")
	plaintext := "Lorem Ipsum is simply dummy text of the printing and typesetting industry. Lorem Ipsum has been the industry's standard dummy text ever since the 1500s, when an unknown printer took a galley of type and scrambled it to make a type specimen book. It has survived not only five centuries, but also the leap into electronic typesetting, remaining essentially unchanged. It was popularised in the 1960s with the release of Letraset sheets containing Lorem Ipsum passages, and more recently with desktop publishing software like Aldus PageMaker including versions of Lorem Ipsum."
	_, err := EncryptText(plaintext, aesKey, "")
	require.EqualError(t, err, "nonce must be provided")

	// Verify that text encryption and decryption works with a generated nonce
	nonce, err := GenerateNonce()
	require.NoError(t, err)
	encryptedtext, err := EncryptText(plaintext, aesKey, nonce)
	require.NoError(t, err)
	decryptedtext, _, err := DecryptText(encryptedtext, aesKey)
	require.NoError(t, err)
	if plaintext != decryptedtext {
		t.Errorf("Original plain text %#v differs from the resulting decrypted text %#v", plaintext, decryptedtext)
	}

	// Verify that decrypt returns an error and empty data if wrong AES encryption key is used
	decryptedtext, _, err = DecryptText(encryptedtext, []byte("s'J!jD`].LC?g&Oa11AgTub,j48ts/96"))
	require.Error(t, err)
	if decryptedtext != "" {
		t.Error("Data decryption failed, empty string should be as result")
	}

	// Verify that decrypt returns an error and empty data if unencrypted input is supplied
	decryptedtext, _, err = DecryptText(plaintext, aesKey)
	require.Error(t, err)
	if decryptedtext != "" {
		t.Errorf("Data decryption failed, empty string should be as result")
	}

	// Verify that a known encrypted text is decrypted to what is expected
	encryptedtext = "0Mfzf6wsN8llrfX0ucDZ6nlc2+QiQfKKedjPPLu5atb2I35L9nUZeJcCnuLVW7CVW3K0h94vSuBLdXnMrj8Vcm0M09shxaoF48IcCpD03XtQbKXqk2hPbsW6+JybvplHIQGr16/PcjUSObGmR9yjf38+qEltApkKvrPjsyw43BX4eE10rL0Bln33UJD7/w+zazRDPFlAcbGtkt0ETKHnvyB3/aCddLipvrhjCXj2ZY/ktRF6h716kJRgXU10dCIQHFYU45MIdxI+k10HK3yZqhI2V0Gp2xjrFV/LRQ7/OS9SFee4asPWUYxbCEsnOzp8qc0dCPFSo1dtADzWnUZnsAcbnjtudT4milfLJc5CxDk1v3ykqQ/ajejwHjWQ7b8U6AsTErbezfdcqrb5IzkLgHb5TosnfrdDmNc9GcKfpsrCHbVY8KgNwMVdtwavLv7d9WM6sooUlZ3t0sABGkzagXQmPRvwLnkSOlie5XrnzWo8/8/4UByLga29CaXO"
	decryptedtext, _, err = DecryptText(encryptedtext, aesKey)
	require.NoError(t, err)
	if decryptedtext != plaintext {
		t.Error("Decryption of text didn't result in expected plaintext result.")
	}
}

func TestEncryptTextNonceLength(t *testing.T) {
	aesKey := []byte("s%zF`.*'5`9.AhI2!B,.~hmbs^.*TL?;")

	for _, tt := range []struct {
		name      string
		nonceSize int
	}{
		{name: "shorter than the GCM nonce", nonceSize: 3},
		{name: "longer than the GCM nonce", nonceSize: 20},
	} {
		t.Run(tt.name, func(t *testing.T) {
			nonce := base64.StdEncoding.EncodeToString(make([]byte, tt.nonceSize))

			encrypted, err := EncryptText("text", aesKey, nonce)

			require.EqualError(t, err, fmt.Sprintf("nonce must be %d bytes, got %d", standardGcmNonceSize, tt.nonceSize))
			require.Empty(t, encrypted)
		})
	}
}

func TestGenerateNonceSuccess(t *testing.T) {
	nonce, err := GenerateNonce()
	require.NoError(t, err)
	require.NotEmpty(t, nonce)

	// Test nonce length
	decodedNonce, err := base64.StdEncoding.DecodeString(nonce)
	require.NoError(t, err)
	require.Len(t, decodedNonce, standardGcmNonceSize)
}

func TestGenerateNonceError(t *testing.T) {
	// Save the original rand.Reader
	originalRandReader := rand.Reader
	defer func() { rand.Reader = originalRandReader }()

	// Replace rand.Reader with a faulty reader
	rand.Reader = &faultyReader{}

	nonce, err := GenerateNonce()
	require.Error(t, err)
	require.Empty(t, nonce)
}

func TestParseAESKey(t *testing.T) {
	raw32ByteKey := []byte("12345678901234567890123456789012")
	encoded32ByteKey := []byte(base64.StdEncoding.EncodeToString(raw32ByteKey))
	encodedShortKey := []byte(base64.StdEncoding.EncodeToString([]byte("short-key")))
	encodedLongKey := []byte(base64.StdEncoding.EncodeToString(make([]byte, 33)))

	const wantErr = "the AES Encryption key must be 32 bytes long, in either plain text or base64-encoded format"

	tests := []struct {
		name    string
		input   []byte
		want    []byte
		wantErr string
	}{
		{
			name:    "nil key",
			wantErr: wantErr,
		},
		{
			name:    "empty key",
			input:   []byte{},
			wantErr: wantErr,
		},
		{
			name:  "raw 32-byte key takes precedence over base64 decoding",
			input: raw32ByteKey,
			want:  raw32ByteKey,
		},
		{
			name:  "valid base64-encoded 32-byte key",
			input: encoded32ByteKey,
			want:  raw32ByteKey,
		},
		{
			name:    "invalid base64",
			input:   []byte("!!!not-valid-base64!!!"),
			wantErr: wantErr,
		},
		{
			name:    "valid base64 with too-short decoded length",
			input:   encodedShortKey,
			wantErr: wantErr,
		},
		{
			name:    "valid base64 with too-long decoded length",
			input:   encodedLongKey,
			wantErr: wantErr,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseAESKey(tt.input)
			if tt.wantErr != "" {
				require.EqualError(t, err, tt.wantErr)
				require.Nil(t, got)
				return
			}
			require.NoError(t, err)
			require.Equal(t, tt.want, got)
		})
	}

	t.Run("raw 32-byte key is copied and does not alias input", func(t *testing.T) {
		input := []byte("passphrasewhichneedstobe32bytes!")
		expected := bytes.Clone(input)

		got, err := ParseAESKey(input)
		require.NoError(t, err)
		require.Equal(t, expected, got)

		clear(got)
		require.Equal(t, expected, input, "wiping returned key must not modify caller input")

		got2, err := ParseAESKey(input)
		require.NoError(t, err)
		clear(input)
		require.Equal(t, expected, got2, "wiping caller input must not modify returned key")
	})
}

func (f *faultyReader) Read(_ []byte) (int, error) {
	return 0, io.ErrUnexpectedEOF
}
