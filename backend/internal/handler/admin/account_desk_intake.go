package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const intakeBodyLimit = 1 << 20

var errIntakeBody = errors.New("Invalid intake request")

func (h *AccountDeskHandler) ImportIntake(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, intakeBodyLimit))
	if err != nil {
		var large *http.MaxBytesError
		if errors.As(err, &large) {
			response.Error(c, http.StatusRequestEntityTooLarge, "Intake request exceeds 1 MiB")
		} else {
			response.BadRequest(c, errIntakeBody.Error())
		}
		return
	}
	items, err := decodeIntake(raw)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	result, err := h.svc.ImportIntake(c.Request.Context(), owner, items)
	deskResult(c, result, err)
}

func intakeToken(d *json.Decoder, want any) bool {
	tok, err := d.Token()
	return err == nil && tok == want
}

// encoding/json accepts repeated keys and folds case when decoding into structs.
// Read this small fixed schema explicitly, and never return parser errors or client-supplied key names.
func decodeIntake(raw []byte) ([]service.AccountDeskIntakeItem, error) {
	if !utf8.Valid(raw) || !intakeUnicodeEscapesOK(raw) {
		return nil, errIntakeBody
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !intakeToken(d, json.Delim('{')) || !intakeToken(d, "items") || !intakeToken(d, json.Delim('[')) {
		return nil, errIntakeBody
	}
	var items []service.AccountDeskIntakeItem
	for d.More() {
		i := len(items)
		if i >= service.AccountDeskIntakeBatchLimit {
			return nil, errors.New("Expected 1 to 100 items")
		}
		if !intakeToken(d, json.Delim('{')) {
			return nil, fmt.Errorf("Invalid items[%d]", i)
		}
		var r service.AccountDeskIntakeItem
		fields := map[string]*string{"account": &r.Account, "password": &r.Password, "second_factor": &r.SecondFactor, "mailbox_url": &r.MailboxURL, "note": &r.Note}
		for d.More() {
			k, err := d.Token()
			key, ok := k.(string)
			dst := fields[key]
			if err != nil || !ok || dst == nil {
				return nil, fmt.Errorf("Invalid field in items[%d]", i)
			}
			delete(fields, key)
			v, err := d.Token()
			value, ok := v.(string)
			if err != nil || !ok {
				return nil, fmt.Errorf("Invalid items[%d].%s", i, key)
			}
			*dst = value
		}
		if !intakeToken(d, json.Delim('}')) {
			return nil, fmt.Errorf("Invalid items[%d]", i)
		}
		items = append(items, r)
	}
	if !intakeToken(d, json.Delim(']')) || !intakeToken(d, json.Delim('}')) {
		return nil, errIntakeBody
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, errIntakeBody
	}
	return items, nil
}

// Go's v1 decoder silently replaces an unpaired escaped surrogate with U+FFFD.
// Reject such input instead of changing a password. Escaped backslashes remain literal.
func intakeUnicodeEscapesOK(b []byte) bool {
	for i := 0; i < len(b); i++ {
		if b[i] != '\\' {
			continue
		}
		i++
		if i >= len(b) || b[i] != 'u' {
			continue
		}
		if i+4 >= len(b) {
			return false
		}
		v, e := strconv.ParseUint(string(b[i+1:i+5]), 16, 16)
		if e != nil {
			return false
		}
		i += 4
		if v < 0xd800 || v > 0xdfff {
			continue
		}
		if v > 0xdbff || i+6 >= len(b) || b[i+1] != '\\' || b[i+2] != 'u' {
			return false
		}
		v, e = strconv.ParseUint(string(b[i+3:i+7]), 16, 16)
		if e != nil || v < 0xdc00 || v > 0xdfff {
			return false
		}
		i += 6
	}
	return true
}

func (h *AccountDeskHandler) ListIntake(c *gin.Context) {
	owner, _, ok := deskActor(c)
	if !ok {
		return
	}
	q, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		response.BadRequest(c, "Invalid intake query")
		return
	}
	for key, values := range q {
		if len(values) != 1 {
			response.BadRequest(c, "Repeated intake query parameter")
			return
		}
		switch key {
		case "page", "page_size", "sort_by", "sort_order":
			if values[0] == "" {
				response.BadRequest(c, "Empty intake query parameter")
				return
			}
		case "timezone":
			if len(values[0]) > 64 {
				response.BadRequest(c, "Invalid timezone")
				return
			}
		default:
			response.BadRequest(c, "Invalid intake query parameter")
			return
		}
	}
	value := func(key, fallback string) string {
		if v, ok := q[key]; ok {
			return v[0]
		}
		return fallback
	}
	page, e1 := strconv.Atoi(value("page", "1"))
	size, e2 := strconv.Atoi(value("page_size", "25"))
	if e1 != nil || e2 != nil {
		response.BadRequest(c, "Invalid pagination")
		return
	}
	result, err := h.svc.ListIntake(c.Request.Context(), owner, page, size, service.AccountDeskIntakeSort{By: value("sort_by", "id"), Order: value("sort_order", "desc")})
	deskResult(c, result, err)
}
