package httpx

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strconv"
	"strings"
)

// ShouldBindJSON decodes the JSON request body into obj and validates required fields.
func (c *Context) ShouldBindJSON(obj any) error {
	if c.Request == nil || c.Request.Body == nil {
		return errors.New("empty request body")
	}
	decoder := json.NewDecoder(c.Request.Body)
	if err := decoder.Decode(obj); err != nil {
		return err
	}
	return validateRequired(obj)
}

// ShouldBind decodes JSON, form, multipart, or query parameters into obj based
// on HTTP method and Content-Type, then validates required struct tags.
func (c *Context) ShouldBind(obj any) error {
	if c.Request == nil {
		return errors.New("nil request")
	}
	contentType := c.ContentType()
	switch {
	case contentType == "application/json":
		return c.ShouldBindJSON(obj)
	case strings.HasPrefix(contentType, "multipart/"):
		if c.Request.MultipartForm == nil {
			if err := c.Request.ParseMultipartForm(32 << 20); err != nil {
				return err
			}
		}
		values := mergeValues(c.Request.URL.Query(), c.Request.PostForm, c.Request.MultipartForm.Value)
		if err := bindValues(obj, values); err != nil {
			return err
		}
		return validateRequired(obj)
	case c.Request.Method == http.MethodGet || c.Request.Method == http.MethodHead || c.Request.Method == http.MethodDelete:
		if err := bindValues(obj, c.Request.URL.Query()); err != nil {
			return err
		}
		return validateRequired(obj)
	default:
		if err := c.Request.ParseForm(); err != nil {
			return err
		}
		values := mergeValues(c.Request.URL.Query(), c.Request.PostForm)
		if len(values) == 0 && c.Request.Body != nil {
			// Fallback: if Content-Type was omitted but body is JSON, decode JSON cleanly.
			if contentType == "" {
				if err := c.ShouldBindJSON(obj); err != nil && !errors.Is(err, io.EOF) {
					return err
				}
				return validateRequired(obj)
			}
		}
		if err := bindValues(obj, values); err != nil {
			return err
		}
		return validateRequired(obj)
	}
}

func mergeValues(sets ...url.Values) url.Values {
	merged := make(url.Values)
	for _, set := range sets {
		for k, vals := range set {
			if len(vals) > 0 {
				merged[k] = vals
			}
		}
	}
	return merged
}

func bindValues(obj any, values url.Values) error {
	rv := reflect.ValueOf(obj)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return errors.New("binding target must be a non-nil pointer")
	}
	elem := rv.Elem()
	if elem.Kind() != reflect.Struct {
		return nil
	}
	return bindStruct(elem, values)
}

func bindStruct(elem reflect.Value, values url.Values) error {
	rt := elem.Type()
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		if !field.IsExported() {
			continue
		}
		fv := elem.Field(i)
		if field.Anonymous && fv.Kind() == reflect.Struct {
			if err := bindStruct(fv, values); err != nil {
				return err
			}
			continue
		}
		key := formTagName(field)
		if key == "-" || key == "" {
			continue
		}
		vals, ok := values[key]
		if !ok || len(vals) == 0 {
			continue
		}
		if err := setFieldValue(fv, vals[0]); err != nil {
			return fmt.Errorf("invalid field %s: %w", key, err)
		}
	}
	return nil
}

func formTagName(field reflect.StructField) string {
	if tag := field.Tag.Get("form"); tag != "" {
		name, _, _ := strings.Cut(tag, ",")
		return name
	}
	if tag := field.Tag.Get("json"); tag != "" {
		name, _, _ := strings.Cut(tag, ",")
		return name
	}
	return field.Name
}

func setFieldValue(fv reflect.Value, raw string) error {
	if fv.Kind() == reflect.Pointer {
		ptr := reflect.New(fv.Type().Elem())
		if err := setScalarValue(ptr.Elem(), raw); err != nil {
			return err
		}
		fv.Set(ptr)
		return nil
	}
	return setScalarValue(fv, raw)
}

func setScalarValue(fv reflect.Value, raw string) error {
	switch fv.Kind() {
	case reflect.String:
		fv.SetString(raw)
		return nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if raw == "" {
			fv.SetInt(0)
			return nil
		}
		n, err := strconv.ParseInt(raw, 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetInt(n)
		return nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if raw == "" {
			fv.SetUint(0)
			return nil
		}
		n, err := strconv.ParseUint(raw, 10, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetUint(n)
		return nil
	case reflect.Float32, reflect.Float64:
		if raw == "" {
			fv.SetFloat(0)
			return nil
		}
		f, err := strconv.ParseFloat(raw, fv.Type().Bits())
		if err != nil {
			return err
		}
		fv.SetFloat(f)
		return nil
	case reflect.Bool:
		if raw == "" {
			fv.SetBool(false)
			return nil
		}
		b, err := strconv.ParseBool(raw)
		if err != nil {
			return err
		}
		fv.SetBool(b)
		return nil
	default:
		return nil
	}
}

func validateRequired(obj any) error {
	rv := reflect.ValueOf(obj)
	if rv.Kind() == reflect.Pointer {
		if rv.IsNil() {
			return errors.New("nil binding target")
		}
		rv = rv.Elem()
	}
	if rv.Kind() != reflect.Struct {
		return nil
	}
	return validateStructRequired(rv)
}

func validateStructRequired(rv reflect.Value) error {
	rt := rv.Type()
	for i := 0; i < rt.NumField(); i++ {
		field := rt.Field(i)
		if !field.IsExported() {
			continue
		}
		fv := rv.Field(i)
		if field.Anonymous && fv.Kind() == reflect.Struct {
			if err := validateStructRequired(fv); err != nil {
				return err
			}
			continue
		}
		tag := field.Tag.Get("binding")
		if tag == "" {
			continue
		}
		for _, rule := range strings.Split(tag, ",") {
			if strings.TrimSpace(rule) == "required" {
				if isMissingRequired(fv) {
					return fmt.Errorf("missing required field %s", field.Name)
				}
			}
		}
	}
	return nil
}

func isMissingRequired(fv reflect.Value) bool {
	switch fv.Kind() {
	case reflect.Slice, reflect.Map:
		return fv.IsNil() || fv.Len() == 0
	case reflect.Pointer, reflect.Interface:
		return fv.IsNil()
	default:
		return fv.IsZero()
	}
}
