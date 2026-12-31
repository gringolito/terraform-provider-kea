package provider

import (
	"context"
	"errors"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/gringolito/terraform-provider-kea/client"
)

// Marks a change Kea may not have saved, which its running configuration can't reveal.
const unsavedKey = "unsaved"

type privateReader interface {
	GetKey(ctx context.Context, key string) ([]byte, diag.Diagnostics)
}

type privateWriter interface {
	SetKey(ctx context.Context, key string, value []byte) diag.Diagnostics
}

func hasUnsaved(ctx context.Context, private privateReader, diags *diag.Diagnostics) bool {
	value, getDiags := private.GetKey(ctx, unsavedKey)
	diags.Append(getDiags...)

	return value != nil
}

// recordWrite reports the outcome of a change and marks whether it has to be
// written again. It returns whether the server applied the change.
func recordWrite(
	ctx context.Context, private privateWriter, object, operation string, err error,
) (bool, diag.Diagnostics) {
	var diags diag.Diagnostics

	mark := func(value []byte) { diags.Append(private.SetKey(ctx, unsavedKey, value)...) }

	if err == nil {
		mark(nil)

		return true, diags
	}

	if _, unsaved := errors.AsType[*client.UnsavedError](err); unsaved {
		mark([]byte("true"))
		diags.AddError(object+" "+operation+" but not saved",
			err.Error()+"\n\nThe server is running the change, and loses it on restart. Apply again to save it.")

		return true, diags
	}

	if _, unanswered := errors.AsType[*client.UnansweredError](err); unanswered {
		mark([]byte("true"))
		diags.AddError(object+" may not have been "+operation, err.Error())

		return false, diags
	}

	diags.AddError(object+" not "+operation, err.Error())

	return false, diags
}

// Terraform plans an update only when something differs, so planUnsaved marks the id unknown.
func planUnsaved(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.State.Raw.IsNull() || req.Plan.Raw.IsNull() || !hasUnsaved(ctx, req.Private, &resp.Diagnostics) {
		return
	}

	resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("id"), types.StringUnknown())...)
	resp.Diagnostics.AddWarning("Unsaved change",
		"The last change may not be in Kea's configuration file. Applying this plan writes it again.")
}
