package httpx

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"sync"

	"github.com/go-playground/validator/v10"
	"github.com/google/uuid"
)

const maxBodyBytes = 1 << 20 // 1 MiB

// Decode strictly decodes a JSON body into v (unknown fields rejected) and validates it.
func Decode(r *http.Request, v any) error { return decode(r, v, false) }

// DecodeOptional is Decode, but an empty body leaves v as is (still validated).
func DecodeOptional(r *http.Request, v any) error { return decode(r, v, true) }

func decode(r *http.Request, v any, optional bool) error {
	body, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, maxBodyBytes))
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return NewError(http.StatusRequestEntityTooLarge, "body_too_large", "Request body is too large")
		}
		return BadRequest("invalid_body", "Could not read request body")
	}
	if len(bytes.TrimSpace(body)) == 0 {
		if optional {
			return Validate(v)
		}
		return BadRequest("invalid_body", "Request body is required")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return BadRequest("invalid_json", jsonErrorMessage(err))
	}
	if dec.More() {
		return BadRequest("invalid_json", "Request body must contain a single JSON object")
	}
	return Validate(v)
}

func jsonErrorMessage(err error) string {
	var se *json.SyntaxError
	var te *json.UnmarshalTypeError
	switch {
	case errors.As(err, &se):
		return fmt.Sprintf("Malformed JSON at offset %d", se.Offset)
	case errors.As(err, &te):
		return fmt.Sprintf("Field %q must be of type %s", te.Field, te.Type)
	case strings.HasPrefix(err.Error(), "json: unknown field "):
		return "Unknown field " + strings.TrimPrefix(err.Error(), "json: unknown field ")
	case errors.Is(err, io.EOF):
		return "Request body is required"
	}
	return "Malformed JSON"
}

var (
	validateOnce sync.Once
	validate     *validator.Validate
)

func validatorInstance() *validator.Validate {
	validateOnce.Do(func() {
		validate = validator.New(validator.WithRequiredStructEnabled())
		validate.RegisterTagNameFunc(func(f reflect.StructField) string {
			name := strings.SplitN(f.Tag.Get("json"), ",", 2)[0]
			if name == "-" {
				return ""
			}
			return name
		})
	})
	return validate
}

// Validate runs struct-tag validation and converts failures to a 400 with per-field details.
func Validate(v any) error {
	rv := reflect.ValueOf(v)
	for rv.Kind() == reflect.Pointer {
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil
	}
	err := validatorInstance().Struct(v)
	if err == nil {
		return nil
	}
	var ve validator.ValidationErrors
	if !errors.As(err, &ve) {
		return BadRequest("validation_failed", err.Error())
	}
	fields := map[string]any{}
	for _, fe := range ve {
		ns := fe.Namespace()
		if i := strings.IndexByte(ns, '.'); i >= 0 {
			ns = ns[i+1:]
		}
		fields[ns] = ruleMessage(fe)
	}
	return BadRequest("validation_failed", "One or more fields are invalid").WithDetails(map[string]any{"fields": fields})
}

func ruleMessage(fe validator.FieldError) string {
	switch fe.Tag() {
	case "required":
		return "is required"
	case "min", "gte":
		return "must be at least " + fe.Param()
	case "max", "lte":
		return "must be at most " + fe.Param()
	case "oneof":
		return "must be one of: " + fe.Param()
	case "email":
		return "must be a valid email address"
	case "len":
		return "must have length " + fe.Param()
	}
	return "failed rule " + fe.Tag()
}

// FieldError builds a 400 for one invalid field (explicit domain checks).
func FieldError(field, msg string) *Error {
	return BadRequest("validation_failed", "One or more fields are invalid").
		WithDetails(map[string]any{"fields": map[string]any{field: msg}})
}

// PathUUID parses a {name} path value as a UUID, returning 404 when it is not one.
func PathUUID(r *http.Request, name string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.Nil, NotFound(name)
	}
	return id, nil
}

// Opt distinguishes "field absent" from "field set to null" from "field set" in PATCH bodies.
type Opt[T any] struct {
	Set  bool
	Null bool
	V    T
}

func (o *Opt[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	if string(bytes.TrimSpace(b)) == "null" {
		o.Null = true
		return nil
	}
	return json.Unmarshal(b, &o.V)
}

// Apply writes the value into dst when set and non-null; a null for a non-nullable field is an error.
func (o Opt[T]) Apply(field string, dst *T) error {
	if !o.Set {
		return nil
	}
	if o.Null {
		return FieldError(field, "cannot be null")
	}
	*dst = o.V
	return nil
}

// ApplyNullable writes the value (or nil for null) into a pointer field when set.
func (o Opt[T]) ApplyNullable(dst **T) {
	if !o.Set {
		return
	}
	if o.Null {
		*dst = nil
		return
	}
	v := o.V
	*dst = &v
}
