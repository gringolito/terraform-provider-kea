package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/attr/xattr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types/basetypes"
	"github.com/hashicorp/terraform-plugin-go/tftypes"

	"github.com/gringolito/terraform-provider-kea/client"
)

var (
	_ basetypes.StringTypable                    = poolRangeType{}
	_ basetypes.StringValuableWithSemanticEquals = poolRange{}
	_ xattr.ValidateableAttribute                = poolRange{}
)

// poolRangeType is an address range, where the server may answer with a
// different notation than the one it was sent.
type poolRangeType struct {
	basetypes.StringType
}

func (t poolRangeType) Equal(o attr.Type) bool {
	other, ok := o.(poolRangeType)

	return ok && t.StringType.Equal(other.StringType)
}

func (poolRangeType) String() string {
	return "poolRangeType"
}

func (poolRangeType) ValueType(context.Context) attr.Value {
	return poolRange{}
}

func (poolRangeType) ValueFromString(
	_ context.Context, value basetypes.StringValue,
) (basetypes.StringValuable, diag.Diagnostics) {
	return poolRange{value}, nil
}

func (t poolRangeType) ValueFromTerraform(ctx context.Context, value tftypes.Value) (attr.Value, error) {
	converted, err := t.StringType.ValueFromTerraform(ctx, value)
	if err != nil {
		return nil, err
	}

	text, ok := converted.(basetypes.StringValue)
	if !ok {
		return nil, fmt.Errorf("unexpected value type %T", converted)
	}

	return poolRange{text}, nil
}

type poolRange struct {
	basetypes.StringValue
}

func (poolRange) Type(context.Context) attr.Type {
	return poolRangeType{}
}

func (v poolRange) Equal(o attr.Value) bool {
	other, ok := o.(poolRange)

	return ok && v.StringValue.Equal(other.StringValue)
}

func (v poolRange) StringSemanticEquals(
	_ context.Context, newValuable basetypes.StringValuable,
) (bool, diag.Diagnostics) {
	other, ok := newValuable.(poolRange)

	return ok && samePool(v.ValueString(), other.ValueString()), nil
}

func (v poolRange) ValidateAttribute(
	_ context.Context, req xattr.ValidateAttributeRequest, resp *xattr.ValidateAttributeResponse,
) {
	if v.IsNull() || v.IsUnknown() {
		return
	}

	if _, err := client.ParsePoolRange(v.ValueString()); err != nil {
		resp.Diagnostics.AddAttributeError(req.Path, "Invalid pool", err.Error())
	}
}

// samePool tells whether two notations cover the same addresses.
func samePool(a, b string) bool {
	aRange, aErr := client.ParsePoolRange(a)
	bRange, bErr := client.ParsePoolRange(b)

	return aErr == nil && bErr == nil && aRange == bRange
}
