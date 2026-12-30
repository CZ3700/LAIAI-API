package server

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"testing"

	"github.com/laiai/laiai-next/core/internal/identity"
	"github.com/laiai/laiai-next/core/internal/invocation"
	"github.com/shopspring/decimal"
)

func TestUsersKYCRedemptionsAnalytics(t *testing.T) {
	srv, db := setupRelayServer(t)

	registerLogin := func(email, pw, role string) (uint64, string) {
		t.Helper()
		wReg, outReg := srv.do(t, http.MethodPost, "/api/auth/register", "", map[string]string{"email": email, "password": pw})
		if wReg.Code != http.StatusCreated {
			t.Fatalf("register %s = %d %v", email, wReg.Code, outReg)
		}
		uid := uint64(outReg["user_id"].(float64))
		if role != "" && role != identity.PlatRoleUser {
			if err := db.Model(&identity.User{}).Where("id = ?", uid).Update("role", role).Error; err != nil {
				t.Fatalf("set role %s: %v", role, err)
			}
		}
		wLogin, outLogin := srv.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": email, "password": pw})
		if wLogin.Code != http.StatusOK {
			t.Fatalf("login %s = %d %v", email, wLogin.Code, outLogin)
		}
		return uid, outLogin["token"].(string)
	}

	suID, suTok := registerLogin("super@test.com", "Password123", identity.PlatRoleSuperadmin)
	admID, admTok := registerLogin("admin@test.com", "Password123", identity.PlatRoleAdmin)
	uID, uTok := registerLogin("alice@test.com", "Password123", identity.PlatRoleUser)

	// 1. Scope filtering on GET /api/admin/users
	wUsers, outUsers := srv.do(t, http.MethodGet, "/api/admin/users?scope=users", suTok, nil)
	if wUsers.Code != http.StatusOK {
		t.Fatalf("scope=users = %d %v", wUsers.Code, outUsers)
	}
	userItems := outUsers["items"].([]any)
	if len(userItems) != 1 || uint64(userItems[0].(map[string]any)["id"].(float64)) != uID {
		t.Fatalf("scope=users unexpected items: %+v", userItems)
	}
	uUID, _ := userItems[0].(map[string]any)["uid"].(string)
	if !regexp.MustCompile(`^10[0-9]{8}$`).MatchString(uUID) {
		t.Fatalf("expected 10-digit tkeapi UID, got %q", uUID)
	}

	wAdmins, outAdmins := srv.do(t, http.MethodGet, "/api/admin/users?scope=admins", suTok, nil)
	if wAdmins.Code != http.StatusOK || len(outAdmins["items"].([]any)) != 2 {
		t.Fatalf("scope=admins = %d %v", wAdmins.Code, outAdmins)
	}

	// 2. Edit user: profile, bindings, pay_enabled=0, model_discounts, password, group
	wUpd, outUpd := srv.do(t, http.MethodPut, fmt.Sprintf("/api/admin/users/%d", uID), suTok, map[string]any{
		"display_name":    "Alice VIP",
		"admin_remark":    "key-account",
		"mobile":          "13800138000",
		"wechat_id":       "wx_alice_001",
		"wechat_name":     "AliceWX",
		"pay_enabled":     0,
		"model_discounts": map[string]float64{"gpt-4o": 0.85},
		"password":        "NewPass999!",
		"group":           "vip",
	})
	if wUpd.Code != http.StatusOK {
		t.Fatalf("PUT user = %d %v", wUpd.Code, outUpd)
	}
	updatedUser := outUpd["user"].(map[string]any)
	if updatedUser["display_name"] != "Alice VIP" || updatedUser["mobile"] != "13800138000" || updatedUser["group"] != "vip" {
		t.Fatalf("unexpected updated user: %+v", updatedUser)
	}

	// Login with updated password succeeds
	if wReLogin, _ := srv.do(t, http.MethodPost, "/api/auth/login", "", map[string]string{"email": "alice@test.com", "password": "NewPass999!"}); wReLogin.Code != http.StatusOK {
		t.Fatalf("re-login with updated password = %d", wReLogin.Code)
	}

	// Search by admin_remark finds Alice
	_, outSearch := srv.do(t, http.MethodGet, "/api/admin/users?scope=users&q=key-account", suTok, nil)
	if len(outSearch["items"].([]any)) != 1 {
		t.Fatalf("search by remark failed: %+v", outSearch)
	}

	// pay_enabled=0 blocks payment methods & create & reflects in wallet
	wMeth, outMeth := srv.do(t, http.MethodGet, "/api/payment/methods", uTok, nil)
	if wMeth.Code != http.StatusOK || outMeth["pay_enabled"] != false {
		t.Fatalf("expected pay_enabled=false on /payment/methods, got %d %v", wMeth.Code, outMeth)
	}
	if wPay, _ := srv.do(t, http.MethodPost, "/api/payment/create", uTok, map[string]any{"provider": "stripe", "amount_usd": "10"}); wPay.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when pay_enabled=0, got %d", wPay.Code)
	}
	_, outWallet := srv.do(t, http.MethodGet, "/api/v1/user/wallet", uTok, nil)
	if outWallet["pay_enabled"] != false {
		t.Fatalf("expected pay_enabled=false on wallet, got %+v", outWallet)
	}

	// RBAC: regular admin cannot update superadmin or delete superadmin/self
	if wForb, _ := srv.do(t, http.MethodPut, fmt.Sprintf("/api/admin/users/%d", suID), admTok, map[string]any{"display_name": "nope"}); wForb.Code != http.StatusForbidden {
		t.Fatalf("admin editing superadmin = %d, want 403", wForb.Code)
	}
	if wDelSu, _ := srv.do(t, http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", suID), suTok, nil); wDelSu.Code != http.StatusForbidden {
		t.Fatalf("delete superadmin = %d, want 403", wDelSu.Code)
	}
	if wDelSelf, _ := srv.do(t, http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", admID), admTok, nil); wDelSelf.Code != http.StatusBadRequest {
		t.Fatalf("delete self = %d, want 400", wDelSelf.Code)
	}

	// 3. Impersonate active normal user succeeds, admin fails
	wImp, outImp := srv.do(t, http.MethodPost, fmt.Sprintf("/api/admin/users/%d/impersonate", uID), admTok, nil)
	if wImp.Code != http.StatusOK {
		t.Fatalf("impersonate user = %d %v", wImp.Code, outImp)
	}
	impTok := outImp["token"].(string)
	_, outMe := srv.do(t, http.MethodGet, "/api/me", impTok, nil)
	if uint64(outMe["user_id"].(float64)) != uID {
		t.Fatalf("impersonated /api/me mismatch: %+v", outMe)
	}
	if wImpAdm, _ := srv.do(t, http.MethodPost, fmt.Sprintf("/api/admin/users/%d/impersonate", admID), suTok, nil); wImpAdm.Code != http.StatusForbidden {
		t.Fatalf("impersonate admin = %d, want 403", wImpAdm.Code)
	}

	// 4. KYC CRUD + default promotion
	wKyc1, kyc1 := srv.do(t, http.MethodPost, fmt.Sprintf("/api/v1/users/%d/kyc", uID), suTok, map[string]any{
		"kyc_type":      "personal",
		"status":        "approved",
		"real_name":     "Alice Zhang",
		"id_doc_number": "110101199001011234",
	})
	if wKyc1.Code != http.StatusCreated || kyc1["is_default"].(float64) != 1 {
		t.Fatalf("create kyc1 = %d %v", wKyc1.Code, kyc1)
	}
	kyc1ID := uint64(kyc1["id"].(float64))
	wKyc2, kyc2 := srv.do(t, http.MethodPost, fmt.Sprintf("/api/v1/users/%d/kyc", uID), suTok, map[string]any{
		"kyc_type":     "enterprise",
		"status":       "pending",
		"company_name": "LAIAI Corp",
		"is_default":   true,
	})
	if wKyc2.Code != http.StatusCreated {
		t.Fatalf("create kyc2 = %d %v", wKyc2.Code, kyc2)
	}
	kyc2ID := uint64(kyc2["id"].(float64))
	// Delete default kyc2 -> kyc1 becomes default again
	if wDelKyc, _ := srv.do(t, http.MethodDelete, fmt.Sprintf("/api/v1/users/%d/kyc/%d", uID, kyc2ID), suTok, nil); wDelKyc.Code != http.StatusOK {
		t.Fatalf("delete kyc2 = %d", wDelKyc.Code)
	}
	wKycList := srv.doRaw(t, http.MethodGet, fmt.Sprintf("/api/v1/users/%d/kyc", uID), suTok)
	if wKycList.Code != http.StatusOK || !containsAll(wKycList.Body.String(), `"id":`+strconv.FormatUint(kyc1ID, 10), `"is_default":1`) {
		t.Fatalf("expected kyc1 promoted to default, got %d %s", wKycList.Code, wKycList.Body.String())
	}

	// 5. Redemptions: enable, generate, redeem, refund, delete group
	if wSet, _ := srv.do(t, http.MethodPut, "/api/v1/redemptions/settings", suTok, map[string]any{"enabled": true}); wSet.Code != http.StatusOK {
		t.Fatalf("enable redemptions = %d", wSet.Code)
	}
	wGen, outGen := srv.do(t, http.MethodPost, "/api/v1/redemptions", suTok, map[string]any{
		"name":           "VIP-PROMO",
		"code_type":      "balance",
		"count":          2,
		"quota":          25.5,
		"max_uses":       2,
		"per_user_limit": 1,
		"remark":         "launch promo",
	})
	if wGen.Code != http.StatusCreated {
		t.Fatalf("generate redemptions = %d %v", wGen.Code, outGen)
	}
	code0 := outGen["codes"].([]any)[0].(string)
	wRedeem, outRedeem := srv.do(t, http.MethodPost, "/api/v1/redemptions/redeem", uTok, map[string]any{"code": code0})
	if wRedeem.Code != http.StatusOK || outRedeem["amount"].(float64) != 25.5 {
		t.Fatalf("redeem code = %d %v", wRedeem.Code, outRedeem)
	}
	_, outGroups := srv.do(t, http.MethodGet, "/api/v1/redemptions/groups", suTok, nil)
	if len(outGroups["data"].([]any)) != 1 {
		t.Fatalf("expected 1 redemption group, got %+v", outGroups)
	}
	_, outCodes := srv.do(t, http.MethodGet, "/api/v1/redemptions?name=VIP-PROMO", suTok, nil)
	codeItems := outCodes["data"].([]any)
	var redeemedID uint64
	for _, it := range codeItems {
		m := it.(map[string]any)
		if m["code"].(string) == code0 {
			redeemedID = uint64(m["id"].(float64))
		}
	}
	if redeemedID == 0 {
		t.Fatalf("redeemed code %s not found in list", code0)
	}
	wRef, outRef := srv.do(t, http.MethodPost, fmt.Sprintf("/api/v1/redemptions/%d/refund-balance", redeemedID), suTok, map[string]any{})
	if wRef.Code != http.StatusOK || outRef["refunded_count"].(float64) != 1 {
		t.Fatalf("refund balance = %d %v", wRef.Code, outRef)
	}
	if wDelGrp, _ := srv.do(t, http.MethodDelete, "/api/v1/redemptions/groups?name=VIP-PROMO", suTok, nil); wDelGrp.Code != http.StatusOK {
		t.Fatalf("delete group = %d", wDelGrp.Code)
	}

	// 6. User Analytics 9-key payload
	var uOrg uint64
	if err := db.Raw("SELECT org_id FROM org_members WHERE user_id = ? LIMIT 1", uID).Scan(&uOrg).Error; err != nil {
		t.Fatal(err)
	}
	// SQLite stores offsets as text. Match the UTC bounds of the raw usage query
	// even when this fixture runs late in the day on a non-UTC development host.
	if err := db.Create(&invocation.Invocation{
		OrgID:     uOrg,
		UserID:    &uID,
		RequestID: "inv-analytics-1",
		CreatedAt: srv.srv.now().UTC(),
		Model:     "gpt-4o",
		Status:    invocation.StatusSuccess,
		CostUSD:   decimal.NewFromFloat(1.25),
	}).Error; err != nil {
		t.Fatal(err)
	}
	wAna, outAna := srv.do(t, http.MethodGet, "/api/v1/users/analytics", suTok, nil)
	if wAna.Code != http.StatusOK {
		t.Fatalf("GET /users/analytics = %d %v", wAna.Code, outAna)
	}
	for _, key := range []string{
		"daily_registrations", "daily_new_arrears", "daily_consumption_rank",
		"monthly_consumption_rank", "monthly_recharge_rank", "total_recharge_rank",
		"model_consumption_rank", "model_user_rank", "referral_user_rank",
	} {
		if _, ok := outAna[key].([]any); !ok {
			t.Fatalf("analytics missing array key %s in %+v", key, outAna)
		}
	}
	if len(outAna["model_consumption_rank"].([]any)) != 1 {
		t.Fatalf("expected 1 model in model_consumption_rank, got %+v", outAna["model_consumption_rank"])
	}

	// 6b. Option 1 wallet accounting (system vs gift credit_category) + wallet-details + user coupons
	wSys, outSys := srv.do(t, http.MethodPost, "/api/admin/credits", suTok, map[string]any{
		"org_id":          uOrg,
		"mode":            "add",
		"credit_category": "system",
		"amount_usd":      "100",
		"reason":          "bank wire",
		"idempotency_key": "test-sys-1",
	})
	if wSys.Code != http.StatusOK {
		t.Fatalf("system credit = %d %v", wSys.Code, outSys)
	}
	wGift, outGift := srv.do(t, http.MethodPost, "/api/admin/credits", suTok, map[string]any{
		"org_id":          uOrg,
		"mode":            "add",
		"credit_category": "gift",
		"amount_usd":      "25",
		"reason":          "campaign bonus",
		"idempotency_key": "test-gift-1",
	})
	if wGift.Code != http.StatusOK {
		t.Fatalf("gift credit = %d %v", wGift.Code, outGift)
	}
	wListU, outListU := srv.do(t, http.MethodGet, "/api/admin/users?scope=users", suTok, nil)
	if wListU.Code != http.StatusOK {
		t.Fatalf("list users = %d %v", wListU.Code, outListU)
	}
	var foundUser map[string]any
	for _, it := range outListU["items"].([]any) {
		m := it.(map[string]any)
		if uint64(m["id"].(float64)) == uID {
			foundUser = m
		}
	}
	if foundUser == nil {
		t.Fatalf("user %d not found in list", uID)
	}
	if _, ok := foundUser["month_spend"]; !ok {
		t.Fatalf("missing month_spend field: %+v", foundUser)
	}
	if _, ok := foundUser["commission_balance"]; !ok {
		t.Fatalf("missing commission_balance field: %+v", foundUser)
	}
	if gotGift, _ := strconv.ParseFloat(fmt.Sprint(foundUser["gift_received"]), 64); gotGift < 25 {
		t.Fatalf("expected gift_received >= 25, got %v", foundUser["gift_received"])
	}

	wWD, outWD := srv.do(t, http.MethodGet, fmt.Sprintf("/api/admin/users/%d/wallet-details", uID), suTok, nil)
	if wWD.Code != http.StatusOK {
		t.Fatalf("wallet-details = %d %v", wWD.Code, outWD)
	}
	sumWD := outWD["summary"].(map[string]any)
	if sumWD["period_recharge"].(float64) < 100 {
		t.Fatalf("expected period_recharge >= 100, got %+v", sumWD)
	}
	if sumWD["period_admin_gift"].(float64) < 25 {
		t.Fatalf("expected period_admin_gift >= 25, got %+v", sumWD)
	}
	if _, ok := outWD["system_entries"].([]any); !ok {
		t.Fatalf("missing system_entries array")
	}
	if _, ok := outWD["gift_entries"].([]any); !ok {
		t.Fatalf("missing gift_entries array")
	}
	if _, ok := outWD["commission_entries"].([]any); !ok {
		t.Fatalf("missing commission_entries array")
	}
	// Verify future date filter excludes past entries
	wWDFut, outWDFut := srv.do(t, http.MethodGet, fmt.Sprintf("/api/admin/users/%d/wallet-details?start_date=2099-01-01&end_date=2099-01-31", uID), suTok, nil)
	if wWDFut.Code != http.StatusOK || len(outWDFut["system_entries"].([]any)) != 0 || len(outWDFut["gift_entries"].([]any)) != 0 {
		t.Fatalf("expected empty filtered wallet-details, got %d %+v", wWDFut.Code, outWDFut)
	}

	// Admin redeem-for-user (balance + model voucher) & GET /users/:id/coupons
	wGenB, outGenB := srv.do(t, http.MethodPost, "/api/v1/redemptions", suTok, map[string]any{
		"name":      "BAL-COUP-TEST",
		"code_type": "balance",
		"count":     1,
		"quota":     15,
	})
	if wGenB.Code != http.StatusCreated {
		t.Fatalf("generate balance code = %d %v", wGenB.Code, outGenB)
	}
	bCode := outGenB["codes"].([]any)[0].(string)
	wAdmBal, outAdmBal := srv.do(t, http.MethodPost, fmt.Sprintf("/api/v1/users/%d/coupons/redeem", uID), suTok, map[string]any{"code": bCode})
	if wAdmBal.Code != http.StatusOK || outAdmBal["code_type"].(string) != "balance" {
		t.Fatalf("admin redeem balance-for-user = %d %v", wAdmBal.Code, outAdmBal)
	}
	wGenV, outGenV := srv.do(t, http.MethodPost, "/api/v1/redemptions", suTok, map[string]any{
		"name":             "MV-PROMO",
		"code_type":        "model_voucher",
		"count":            1,
		"quota":            12,
		"voucher_discount": 0.85,
		"allowed_models":   []string{"gpt-4o"},
		"valid_days":       30,
	})
	if wGenV.Code != http.StatusCreated {
		t.Fatalf("generate model voucher = %d %v", wGenV.Code, outGenV)
	}
	if aid, _ := outGenV["activity_id"].(string); !regexp.MustCompile(`^[0-9]{4}$`).MatchString(aid) {
		t.Fatalf("expected 4-digit activity_id, got %q", aid)
	}
	vCode := outGenV["codes"].([]any)[0].(string)
	wAdmRed, outAdmRed := srv.do(t, http.MethodPost, fmt.Sprintf("/api/v1/users/%d/coupons/redeem", uID), suTok, map[string]any{"code": vCode})
	if wAdmRed.Code != http.StatusOK || outAdmRed["code_type"].(string) != "model_voucher" {
		t.Fatalf("admin redeem-for-user = %d %v", wAdmRed.Code, outAdmRed)
	}
	wCoup, outCoup := srv.do(t, http.MethodGet, fmt.Sprintf("/api/v1/users/%d/coupons", uID), suTok, nil)
	if wCoup.Code != http.StatusOK {
		t.Fatalf("GET coupons = %d %v", wCoup.Code, outCoup)
	}
	coupons := outCoup["coupons"].([]any)
	if len(coupons) < 2 {
		t.Fatalf("expected >= 2 coupons (balance + model_voucher), got %d %+v", len(coupons), coupons)
	}
	foundVoucherActive := false
	foundBalanceCredited := false
	for _, it := range coupons {
		cm := it.(map[string]any)
		if cm["code_type"].(string) == "model_voucher" && cm["status"].(string) == "active" && cm["voidable"].(bool) {
			foundVoucherActive = true
		}
		if cm["code_type"].(string) == "balance" && cm["status"].(string) == "credited" && !cm["voidable"].(bool) {
			foundBalanceCredited = true
		}
	}
	if !foundVoucherActive || !foundBalanceCredited {
		t.Fatalf("expected active voidable model_voucher and credited balance coupon in %+v", coupons)
	}
	_, _ = srv.do(t, http.MethodDelete, "/api/v1/redemptions/groups?name=BAL-COUP-TEST", suTok, nil)
	_, _ = srv.do(t, http.MethodDelete, "/api/v1/redemptions/groups?name=MV-PROMO", suTok, nil)

	// 7. Delete normal user succeeds; admin row remains intact
	if wDelU, _ := srv.do(t, http.MethodDelete, fmt.Sprintf("/api/admin/users/%d", uID), suTok, nil); wDelU.Code != http.StatusOK {
		t.Fatalf("delete normal user = %d", wDelU.Code)
	}
	if wGetDel, _ := srv.do(t, http.MethodGet, fmt.Sprintf("/api/admin/users/%d", uID), suTok, nil); wGetDel.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after deleting user, got %d", wGetDel.Code)
	}
}

func containsAll(haystack string, needles ...string) bool {
	for _, n := range needles {
		found := false
		for i := 0; i+len(n) <= len(haystack); i++ {
			if haystack[i:i+len(n)] == n {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}
