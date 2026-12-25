package server

import (
	"cmp"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type UserKYCRow struct {
	ID                 uint64     `gorm:"primaryKey" json:"id"`
	UserID             uint64     `gorm:"column:user_id" json:"user_id"`
	KYCType            string     `gorm:"column:kyc_type" json:"kyc_type"`
	Status             string     `gorm:"column:status" json:"status"`
	IsDefault          int8       `gorm:"column:is_default" json:"is_default"`
	RealName           string     `gorm:"column:real_name" json:"real_name"`
	IDDocType          string     `gorm:"column:id_doc_type" json:"id_doc_type"`
	IDDocNumber        string     `gorm:"column:id_doc_number" json:"id_doc_number"`
	PersonalEmail      string     `gorm:"column:personal_email" json:"personal_email"`
	PersonalPhone      string     `gorm:"column:personal_phone" json:"personal_phone"`
	IDDocFrontURL      string     `gorm:"column:id_doc_front_url" json:"id_doc_front_url"`
	IDDocBackURL       string     `gorm:"column:id_doc_back_url" json:"id_doc_back_url"`
	CompanyName        string     `gorm:"column:company_name" json:"company_name"`
	CompanyDocType     string     `gorm:"column:company_doc_type" json:"company_doc_type"`
	CompanyDocNumber   string     `gorm:"column:company_doc_number" json:"company_doc_number"`
	CompanyEmail       string     `gorm:"column:company_email" json:"company_email"`
	CompanyPhone       string     `gorm:"column:company_phone" json:"company_phone"`
	BusinessLicenseURL string     `gorm:"column:business_license_url" json:"business_license_url"`
	TaxRegistrationURL string     `gorm:"column:tax_registration_url" json:"tax_registration_url"`
	LegalNotarization  string     `gorm:"column:legal_notarization_url" json:"legal_notarization_url"`
	ValidityType       string     `gorm:"column:validity_type" json:"validity_type"`
	ExpireAt           *time.Time `gorm:"column:expire_at" json:"expire_at"`
	RejectReason       string     `gorm:"column:reject_reason" json:"reject_reason"`
	AdminRemark        string     `gorm:"column:admin_remark" json:"admin_remark"`
	CreatedAt          time.Time  `gorm:"column:created_at;autoCreateTime" json:"created_at"`
	UpdatedAt          time.Time  `gorm:"column:updated_at;autoUpdateTime" json:"updated_at"`
}

func (UserKYCRow) TableName() string { return "user_kyc" }

type userKYCPayload struct {
	KYCType            *string `json:"kyc_type"`
	Status             *string `json:"status"`
	IsDefault          *bool   `json:"is_default"`
	RealName           *string `json:"real_name"`
	IDDocType          *string `json:"id_doc_type"`
	IDDocNumber        *string `json:"id_doc_number"`
	PersonalEmail      *string `json:"personal_email"`
	PersonalPhone      *string `json:"personal_phone"`
	IDDocFrontURL      *string `json:"id_doc_front_url"`
	IDDocBackURL       *string `json:"id_doc_back_url"`
	CompanyName        *string `json:"company_name"`
	CompanyDocType     *string `json:"company_doc_type"`
	CompanyDocNumber   *string `json:"company_doc_number"`
	CompanyEmail       *string `json:"company_email"`
	CompanyPhone       *string `json:"company_phone"`
	BusinessLicenseURL *string `json:"business_license_url"`
	TaxRegistrationURL *string `json:"tax_registration_url"`
	LegalNotarization  *string `json:"legal_notarization_url"`
	ValidityType       *string `json:"validity_type"`
	ExpireAt           *string `json:"expire_at"`
	RejectReason       *string `json:"reject_reason"`
	AdminRemark        *string `json:"admin_remark"`
}

func parseOptionalTime(raw *string) (*time.Time, bool) {
	if raw == nil {
		return nil, false
	}
	s := strings.TrimSpace(*raw)
	if s == "" {
		return nil, true
	}
	for _, layout := range []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05",
		"2006-01-02",
	} {
		if t, err := time.Parse(layout, s); err == nil {
			u := t.UTC()
			return &u, true
		}
	}
	return nil, false
}

func validKYCType(t string) bool {
	return t == "personal" || t == "enterprise"
}

func validKYCStatus(st string) bool {
	return st == "pending" || st == "approved" || st == "rejected"
}

func (s *Server) v1AdminListUserKYC(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	rows := make([]UserKYCRow, 0)
	if err := s.readOnly().WithContext(c.Request.Context()).
		Where("user_id = ?", uid).
		Order("id ASC").
		Find(&rows).Error; err != nil {
		fail(c, http.StatusInternalServerError, "query kyc records failed")
		return
	}
	c.JSON(http.StatusOK, rows)
}

func (s *Server) v1AdminCreateUserKYC(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	var req userKYCPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid kyc payload")
		return
	}
	kycType := "personal"
	if req.KYCType != nil && strings.TrimSpace(*req.KYCType) != "" {
		kycType = strings.ToLower(strings.TrimSpace(*req.KYCType))
	}
	if !validKYCType(kycType) {
		fail(c, http.StatusBadRequest, "invalid kyc_type (personal|enterprise)")
		return
	}
	status := "approved"
	if req.Status != nil && strings.TrimSpace(*req.Status) != "" {
		status = strings.ToLower(strings.TrimSpace(*req.Status))
	}
	if !validKYCStatus(status) {
		fail(c, http.StatusBadRequest, "invalid status (pending|approved|rejected)")
		return
	}
	validityType := "long_term"
	if req.ValidityType != nil && strings.TrimSpace(*req.ValidityType) != "" {
		validityType = strings.ToLower(strings.TrimSpace(*req.ValidityType))
	}
	if validityType != "long_term" && validityType != "fixed" {
		validityType = "long_term"
	}
	expireAt, _ := parseOptionalTime(req.ExpireAt)
	if validityType == "long_term" {
		expireAt = nil
	}
	now := s.now().UTC()
	str := func(p *string) string {
		if p == nil {
			return ""
		}
		return strings.TrimSpace(*p)
	}
	row := UserKYCRow{
		UserID:             uid,
		KYCType:            kycType,
		Status:             status,
		RealName:           str(req.RealName),
		IDDocType:          cmp.Or(str(req.IDDocType), "id_card"),
		IDDocNumber:        str(req.IDDocNumber),
		PersonalEmail:      str(req.PersonalEmail),
		PersonalPhone:      str(req.PersonalPhone),
		IDDocFrontURL:      str(req.IDDocFrontURL),
		IDDocBackURL:       str(req.IDDocBackURL),
		CompanyName:        str(req.CompanyName),
		CompanyDocType:     cmp.Or(str(req.CompanyDocType), "unified_social_credit_code"),
		CompanyDocNumber:   str(req.CompanyDocNumber),
		CompanyEmail:       str(req.CompanyEmail),
		CompanyPhone:       str(req.CompanyPhone),
		BusinessLicenseURL: str(req.BusinessLicenseURL),
		TaxRegistrationURL: str(req.TaxRegistrationURL),
		LegalNotarization:  str(req.LegalNotarization),
		ValidityType:       validityType,
		ExpireAt:           expireAt,
		RejectReason:       str(req.RejectReason),
		AdminRemark:        str(req.AdminRemark),
		CreatedAt:          now,
		UpdatedAt:          now,
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var existingCnt int64
		if err := tx.Model(&UserKYCRow{}).Where("user_id = ?", uid).Count(&existingCnt).Error; err != nil {
			return err
		}
		makeDefault := (req.IsDefault != nil && *req.IsDefault) || existingCnt == 0
		if makeDefault {
			if err := tx.Model(&UserKYCRow{}).Where("user_id = ?", uid).Update("is_default", 0).Error; err != nil {
				return err
			}
			row.IsDefault = 1
		}
		return tx.Create(&row).Error
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, "create kyc record failed")
		return
	}
	s.writeAudit(c, "user_kyc_create", strconv.FormatUint(uid, 10), "created kyc type="+kycType+" status="+status)
	c.JSON(http.StatusCreated, row)
}

func (s *Server) v1AdminUpdateUserKYC(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	kycID, err := strconv.ParseUint(c.Param("kycId"), 10, 64)
	if err != nil || kycID == 0 {
		fail(c, http.StatusBadRequest, "invalid kyc id")
		return
	}
	var req userKYCPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid kyc payload")
		return
	}
	updates := map[string]any{}
	setStr := func(col string, p *string) {
		if p != nil {
			updates[col] = strings.TrimSpace(*p)
		}
	}
	if req.KYCType != nil {
		t := strings.ToLower(strings.TrimSpace(*req.KYCType))
		if !validKYCType(t) {
			fail(c, http.StatusBadRequest, "invalid kyc_type (personal|enterprise)")
			return
		}
		updates["kyc_type"] = t
	}
	if req.Status != nil {
		st := strings.ToLower(strings.TrimSpace(*req.Status))
		if !validKYCStatus(st) {
			fail(c, http.StatusBadRequest, "invalid status (pending|approved|rejected)")
			return
		}
		updates["status"] = st
	}
	setStr("real_name", req.RealName)
	setStr("id_doc_type", req.IDDocType)
	setStr("id_doc_number", req.IDDocNumber)
	setStr("personal_email", req.PersonalEmail)
	setStr("personal_phone", req.PersonalPhone)
	setStr("id_doc_front_url", req.IDDocFrontURL)
	setStr("id_doc_back_url", req.IDDocBackURL)
	setStr("company_name", req.CompanyName)
	setStr("company_doc_type", req.CompanyDocType)
	setStr("company_doc_number", req.CompanyDocNumber)
	setStr("company_email", req.CompanyEmail)
	setStr("company_phone", req.CompanyPhone)
	setStr("business_license_url", req.BusinessLicenseURL)
	setStr("tax_registration_url", req.TaxRegistrationURL)
	setStr("legal_notarization_url", req.LegalNotarization)
	setStr("reject_reason", req.RejectReason)
	setStr("admin_remark", req.AdminRemark)
	if req.ValidityType != nil {
		vt := strings.ToLower(strings.TrimSpace(*req.ValidityType))
		if vt == "long_term" || vt == "fixed" {
			updates["validity_type"] = vt
			if vt == "long_term" {
				updates["expire_at"] = nil
			}
		}
	}
	if req.ExpireAt != nil {
		if t, ok := parseOptionalTime(req.ExpireAt); ok {
			updates["expire_at"] = t
		}
	}

	var updated UserKYCRow
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("id = ? AND user_id = ?", kycID, uid).First(&updated).Error; err != nil {
			return err
		}
		if req.IsDefault != nil && *req.IsDefault {
			if err := tx.Model(&UserKYCRow{}).Where("user_id = ?", uid).Update("is_default", 0).Error; err != nil {
				return err
			}
			updates["is_default"] = 1
		} else if req.IsDefault != nil && !*req.IsDefault {
			updates["is_default"] = 0
		}
		updates["updated_at"] = s.now().UTC()
		if err := tx.Model(&UserKYCRow{}).Where("id = ? AND user_id = ?", kycID, uid).Updates(updates).Error; err != nil {
			return err
		}
		return tx.Where("id = ? AND user_id = ?", kycID, uid).First(&updated).Error
	})
	if err != nil {
		fail(c, http.StatusNotFound, "kyc record not found")
		return
	}
	s.writeAudit(c, "user_kyc_update", strconv.FormatUint(uid, 10), "updated kyc id="+strconv.FormatUint(kycID, 10))
	c.JSON(http.StatusOK, updated)
}

func (s *Server) v1AdminDeleteUserKYC(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	kycID, err := strconv.ParseUint(c.Param("kycId"), 10, 64)
	if err != nil || kycID == 0 {
		fail(c, http.StatusBadRequest, "invalid kyc id")
		return
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var row UserKYCRow
		if err := tx.Where("id = ? AND user_id = ?", kycID, uid).First(&row).Error; err != nil {
			return err
		}
		if err := tx.Delete(&row).Error; err != nil {
			return err
		}
		if row.IsDefault == 1 {
			var next UserKYCRow
			if err := tx.Where("user_id = ?", uid).Order("id ASC").First(&next).Error; err == nil {
				_ = tx.Model(&UserKYCRow{}).Where("id = ?", next.ID).Update("is_default", 1).Error
			}
		}
		return nil
	})
	if err != nil {
		fail(c, http.StatusNotFound, "kyc record not found")
		return
	}
	s.writeAudit(c, "user_kyc_delete", strconv.FormatUint(uid, 10), "deleted kyc id="+strconv.FormatUint(kycID, 10))
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": kycID})
}

func (s *Server) v1AdminSetDefaultUserKYC(c *gin.Context) {
	uid, err := strconv.ParseUint(c.Param("id"), 10, 64)
	if err != nil || uid == 0 {
		fail(c, http.StatusBadRequest, "invalid user id")
		return
	}
	kycID, err := strconv.ParseUint(c.Param("kycId"), 10, 64)
	if err != nil || kycID == 0 {
		fail(c, http.StatusBadRequest, "invalid kyc id")
		return
	}
	err = s.db.WithContext(c.Request.Context()).Transaction(func(tx *gorm.DB) error {
		var row UserKYCRow
		if err := tx.Where("id = ? AND user_id = ?", kycID, uid).First(&row).Error; err != nil {
			return err
		}
		if err := tx.Model(&UserKYCRow{}).Where("user_id = ?", uid).Update("is_default", 0).Error; err != nil {
			return err
		}
		return tx.Model(&UserKYCRow{}).Where("id = ?", kycID).Update("is_default", 1).Error
	})
	if err != nil {
		fail(c, http.StatusNotFound, "kyc record not found")
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "id": kycID})
}
