// Copyright (c) HashiCorp, Inc.
// SPDX-License-Identifier: MPL-2.0

package client

import (
	"bytes"
	"encoding/json"
	"fmt"
	"unicode/utf8"
)

// maximumErrorTextLength bounds one text of an error body, in bytes.
const maximumErrorTextLength = 2048

// maximumErrorBodyLength bounds the body an error message prints, in bytes.
const maximumErrorBodyLength = 4096

// redactedErrorKeys are the members of an error body that echo the request
// back: input carries the submitted value, and ctx the validator's context.
// Neither belongs in a diagnostic.
var redactedErrorKeys = []string{"input", "ctx"}

// redactErrorBody returns an error response's body with the request echo
// removed at every level and each text shortened to maximumErrorTextLength.
// JSON stays valid JSON, because callers read its members; a body that needs
// no change is returned as it came.
func redactErrorBody(body []byte) string {
	var document any
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if !json.Valid(body) || decoder.Decode(&document) != nil {
		return shortenErrorText(string(body), maximumErrorTextLength)
	}
	redacted, isChanged := redactErrorValue(document)
	if !isChanged {
		return string(body)
	}
	var encoded bytes.Buffer
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if encodeError := encoder.Encode(redacted); encodeError != nil {
		return "the error body could not be read"
	}
	return string(bytes.TrimSpace(encoded.Bytes()))
}

// redactErrorValue redacts one decoded JSON value in place and reports
// whether anything changed.
func redactErrorValue(value any) (any, bool) {
	isChanged := false
	switch typed := value.(type) {
	case string:
		shortened := shortenErrorText(typed, maximumErrorTextLength)
		return shortened, shortened != typed
	case []any:
		for index, element := range typed {
			redacted, isElementChanged := redactErrorValue(element)
			typed[index] = redacted
			isChanged = isChanged || isElementChanged
		}
	case map[string]any:
		for _, key := range redactedErrorKeys {
			if _, isPresent := typed[key]; isPresent {
				delete(typed, key)
				isChanged = true
			}
		}
		for key, member := range typed {
			redacted, isMemberChanged := redactErrorValue(member)
			typed[key] = redacted
			isChanged = isChanged || isMemberChanged
		}
	}
	return value, isChanged
}

// shortenErrorText cuts text to at most maximum bytes, at the start of a
// character, and says how much is missing.
func shortenErrorText(text string, maximum int) string {
	if len(text) <= maximum {
		return text
	}
	end := maximum
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return fmt.Sprintf("%s... (%d more bytes)", text[:end], len(text)-end)
}
