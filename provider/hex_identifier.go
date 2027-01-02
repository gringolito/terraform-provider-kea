package provider

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"regexp"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"
)

// hexNotation is pairs of hexadecimal digits with one kind of separator, or none.
var hexNotation = regexp.MustCompile(
	`^[[:xdigit:]]{2}((:[[:xdigit:]]{2})*|(-[[:xdigit:]]{2})*|([[:xdigit:]]{2})*)$`)

var hexSeparators = strings.NewReplacer(":", "", "-", "")

func parseHex(value string) ([]byte, bool) {
	if !hexNotation.MatchString(value) {
		return nil, false
	}

	decoded, err := hex.DecodeString(hexSeparators.Replace(value))

	return decoded, err == nil
}

// canonicalHex writes bytes in lower case with colons. A value that doesn't
// parse is returned as it is.
func canonicalHex(value string) string {
	decoded, ok := parseHex(value)
	if !ok {
		return value
	}

	return net.HardwareAddr(decoded).String()
}

// hexFormat validates a string of minBytes to maxBytes bytes written in hexadecimal.
type hexFormat struct {
	name               string
	minBytes, maxBytes int
}

// parse returns value in canonical notation.
func (v hexFormat) parse(value string) (string, error) {
	decoded, ok := parseHex(value)
	if !ok || len(decoded) < v.minBytes || len(decoded) > v.maxBytes {
		return "", fmt.Errorf("%q is not %d to %d bytes in hexadecimal, such as 01:aa:bb:cc, 01-aa-bb-cc or 01aabbcc",
			value, v.minBytes, v.maxBytes)
	}

	return canonicalHex(value), nil
}

func (v hexFormat) Description(context.Context) string {
	return fmt.Sprintf("%d to %d bytes in hexadecimal", v.minBytes, v.maxBytes)
}

func (v hexFormat) MarkdownDescription(ctx context.Context) string {
	return v.Description(ctx)
}

func (v hexFormat) ValidateString(_ context.Context, req validator.StringRequest, resp *validator.StringResponse) {
	if req.ConfigValue.IsNull() || req.ConfigValue.IsUnknown() {
		return
	}

	if _, err := v.parse(req.ConfigValue.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid "+v.name, err.Error()+".")
	}
}

var (
	_ basetypes.StringTypable                    = hexType{}
	_ basetypes.StringValuableWithSemanticEquals = hexValue{}
)

// hexType is a string of bytes, equal to the same bytes in another notation.
type hexType struct {
	basetypes.StringType
}

func (t hexType) Equal(other attr.Type) bool {
	o, ok := other.(hexType)

	return ok && t.StringType.Equal(o.StringType)
}

func (hexType) String() string {
	return "hexType"
}

func (hexType) ValueType(context.Context) attr.Value {
	return hexValue{}
}

func (hexType) ValueFromString(
	_ context.Context, value basetypes.StringValue,
) (basetypes.StringValuable, diag.Diagnostics) {
	return hexValue{value}, nil
}

func (t hexType) ValueFromTerraform(ctx context.Context, value tftypes.Value) (attr.Value, error) {
	converted, err := t.StringType.ValueFromTerraform(ctx, value)
	if err != nil {
		return nil, err
	}

	str, ok := converted.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", converted)
	}

	return hexValue{str}, nil
}

type hexValue struct {
	basetypes.StringValue
}

func (v hexValue) Equal(other attr.Value) bool {
	o, ok := other.(hexValue)

	return ok && v.StringValue.Equal(o.StringValue)
}

func (hexValue) Type(context.Context) attr.Type {
	return hexType{}
}

func (v hexValue) StringSemanticEquals(
	_ context.Context, other basetypes.StringValuable,
) (bool, diag.Diagnostics) {
	o, ok := other.(hexValue)
	if !ok {
		return false, diag.Diagnostics{diag.NewErrorDiagnostic(
			"Unexpected value type", fmt.Sprintf("Expected %T, got %T.", v, other))}
	}

	return canonicalHex(v.ValueString()) == canonicalHex(o.ValueString()), nil
}
