package activity_log

import (
	"context"
	"testing"
)

func mapStorageLog(t *testing.T, record string) *ActivityLog {
	t.Helper()
	row, err := (&ActivityLogMapper{}).Map(context.Background(), record)
	if err != nil {
		t.Fatalf("Map returned an error: %v", err)
	}
	return row
}

func TestMapStorageAccountLogWithoutResourceID(t *testing.T) {
	row := mapStorageLog(t, `{"operationName":"Microsoft.Compute/virtualMachines/write","category":"Administrative","resultType":"Success","correlationId":"c-1","level":"Informational","tenantId":"t-1"}`)

	for name, got := range map[string]*string{
		"resource_id":            row.ResourceID,
		"resource_group_name":    row.ResourceGroupName,
		"resource_provider_name": row.ResourceProviderName,
		"resource_type":          row.ResourceType,
		"subscription_id":        row.SubscriptionID,
	} {
		if got != nil {
			t.Errorf("%s = %q, want empty", name, *got)
		}
	}

	// the rest of the record still maps
	if row.OperationName == nil || *row.OperationName != "Microsoft.Compute/virtualMachines/write" {
		t.Errorf("operation_name = %v, want the record's value", row.OperationName)
	}
	if row.CorrelationID == nil || *row.CorrelationID != "c-1" {
		t.Errorf("correlation_id = %v, want c-1", row.CorrelationID)
	}
	if row.TenantID == nil || *row.TenantID != "t-1" {
		t.Errorf("tenant_id = %v, want t-1", row.TenantID)
	}
}

func TestMapStorageAccountLogWithResourceID(t *testing.T) {
	const id = "/subscriptions/sub-1/resourceGroups/rg-1/providers/Microsoft.Compute/virtualMachines/vm-1"
	row := mapStorageLog(t, `{"resourceId":"`+id+`","operationName":"op"}`)

	want := map[string]string{
		"resource_id":            id,
		"resource_group_name":    "rg-1",
		"resource_provider_name": "Microsoft.Compute",
		"resource_type":          "virtualMachines",
		"subscription_id":        "sub-1",
	}
	got := map[string]*string{
		"resource_id":            row.ResourceID,
		"resource_group_name":    row.ResourceGroupName,
		"resource_provider_name": row.ResourceProviderName,
		"resource_type":          row.ResourceType,
		"subscription_id":        row.SubscriptionID,
	}
	for name, w := range want {
		if got[name] == nil || *got[name] != w {
			t.Errorf("%s = %v, want %q", name, got[name], w)
		}
	}
}
