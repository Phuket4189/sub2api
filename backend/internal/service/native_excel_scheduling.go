package service

import "context"

type nativeExcelSchedulingContextKey struct{}

// Only the explicitly connected groups acquire the tool namespace. Normal
// models and unrelated groups retain their existing scheduler behavior.
func (s *NativeExcelService) candidateAllowed(ctx context.Context, groupID *int64, a *Account, model string) bool {
	if s == nil || a == nil {
		return !nativeExcelManaged(a)
	}
	_, toolModel := nativeExcelBillingBaseModel(model)
	if !toolModel && !nativeExcelManaged(a) {
		return true
	}
	c := s.config.Load()
	if c == nil {
		loaded, e := s.Config(ctx)
		if e != nil {
			return false
		}
		s.config.CompareAndSwap(nil, &loaded)
		c = s.config.Load()
	}
	owned := groupID != nil && (nativeExcelHasID(c.GroupIDs, *groupID) || nativeExcelHasID(c.RetiredGroups, *groupID))
	if owned && toolModel {
		markNativeExcelSelected(ctx)
		if !c.Enabled || len(c.Accounts) != 1 || a.ID != c.Accounts[0] {
			return false
		}
		for _, m := range c.Models {
			if model == m {
				return true
			}
		}
		return false
	}
	return !nativeExcelManaged(a)
}
func nativeExcelRetiredGroups(old NativeExcelConfig, current []int64) []int64 {
	return nativeExcelRetired(NativeExcelConfig{Accounts: old.GroupIDs, RetiredAccounts: old.RetiredGroups}, current)
}
