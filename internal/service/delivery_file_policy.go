package service

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"sort"
	"strings"

	"filecodebox/internal/config"
	"filecodebox/internal/model"
	"filecodebox/pkg/validator"
	"gorm.io/gorm"
)

var ErrDeliveryFilePolicy = errors.New("文件不满足初始化时及当前的全站／寄件码大小或类型规则；可取消原上传后重新开始")
var ErrDeliveryFilePolicyInput = errors.New("每码大小上限必须为继承或不超过当前全站限制的正整数，类型白名单必须使用有效扩展名或 MIME 规则")
var allowRulePattern = regexp.MustCompile(`^(\*|\*/\*|\.?[a-z0-9][a-z0-9._+-]*|[a-z0-9][a-z0-9!#$&^_.+-]*/(\*|[a-z0-9][a-z0-9!#$&^_.+-]*))$`)

func normalizeDeliveryFileRules(input *DeliveryInput, cfg config.DynamicConfig) error {
	if input.MaxFileSize > 0 && input.MaxFileSize > cfg.UploadSize {
		return ErrDeliveryFilePolicyInput
	}
	return normalizeDeliveryFileRuleSyntax(input)
}

func normalizeDeliveryFileRuleSyntax(input *DeliveryInput) error {
	if input.MaxFileSize < 0 || len(input.AllowedFileTypes) > 64 {
		return ErrDeliveryFilePolicyInput
	}
	seen := map[string]bool{}
	rules := []string{}
	for _, value := range input.AllowedFileTypes {
		value = strings.ToLower(strings.TrimSpace(value))
		if len(value) > 128 || !allowRulePattern.MatchString(value) {
			return ErrDeliveryFilePolicyInput
		}
		if !strings.Contains(value, "/") && value != "*" && !strings.HasPrefix(value, ".") {
			value = "." + value
		}
		if !seen[value] {
			rules = append(rules, value)
			seen[value] = true
		}
	}
	sort.Strings(rules)
	input.AllowedFileTypes = rules
	return nil
}

type deliveryFileSnapshot struct {
	Version       int                         `json:"v"`
	Name          string                      `json:"name"`
	Size          int64                       `json:"size"`
	MaxSize       int64                       `json:"max_size"`
	GlobalTypes   []string                    `json:"global_types"`
	DeliveryTypes []string                    `json:"delivery_types"`
	Evidence      *validator.FileTypeEvidence `json:"evidence,omitempty"`
	ContentType   string                      `json:"content_type,omitempty"`
}

// Capture inside the initialization write transaction. The policy is not part
// of the caller's init hash, so a replay never replaces its original limits.
func captureDeliveryFilePolicy(ctx context.Context, tx *gorm.DB, cfg config.DynamicConfig, state *model.UploadSession, name string, size int64) error {
	if state.Kind == "text" {
		return nil
	}
	if state.DeliveryID == nil {
		if state.CollectionID == "" {
			return nil
		}
		snapshot := deliveryFileSnapshot{Version: 1, Name: name, Size: size, MaxSize: cfg.UploadSize, GlobalTypes: append([]string(nil), cfg.AllowedFileTypes...)}
		encoded, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		state.FilePolicySnapshot = string(encoded)
		return nil
	}
	auth, provided := DeliveryAuthorizationFrom(ctx)
	if !provided {
		return ErrDeliverySession
	}
	code, err := ValidateDeliveryAuthorization(tx, auth)
	if err != nil {
		return err
	}
	maximum := cfg.UploadSize
	if code.MaxFileSize > 0 {
		maximum = min(maximum, code.MaxFileSize)
	}
	snapshot := deliveryFileSnapshot{Version: 1, Name: name, Size: size, MaxSize: maximum, GlobalTypes: append([]string(nil), cfg.AllowedFileTypes...), DeliveryTypes: append([]string(nil), code.AllowedFileTypes...)}
	if size < 0 || size > maximum || !validator.IsDeclaredTypeAllowed(name, snapshot.GlobalTypes) || !validator.IsDeclaredTypeAllowed(name, snapshot.DeliveryTypes) {
		return ErrDeliveryFilePolicy
	}
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	state.FilePolicySnapshot = string(encoded)
	return nil
}

// Apply all four rule sets separately: concatenation would widen a whitelist.
func checkDeliverySnapshot(tx *gorm.DB, cfg config.DynamicConfig, state *model.UploadSession, snapshot deliveryFileSnapshot, contentType string, evidence *validator.FileTypeEvidence) error {
	code, err := ValidateDeliveryAuthorization(tx, DeliveryAuthorization{ID: *state.DeliveryID, Version: state.DeliveryVersion, Deadline: state.AbsoluteExpiresAt})
	if err != nil {
		return err
	}
	maximum := min(snapshot.MaxSize, cfg.UploadSize)
	if code.MaxFileSize > 0 {
		maximum = min(maximum, code.MaxFileSize)
	}
	if snapshot.Size > maximum {
		return ErrDeliveryFilePolicy
	}
	for _, rules := range [][]string{snapshot.GlobalTypes, snapshot.DeliveryTypes, cfg.AllowedFileTypes, code.AllowedFileTypes} {
		if !validator.IsDeclaredTypeAllowed(snapshot.Name, rules) {
			return ErrDeliveryFilePolicy
		}
		if evidence != nil {
			if err := validator.ValidateFileEvidence(snapshot.Name, contentType, *evidence, rules); err != nil {
				return ErrDeliveryFilePolicy
			}
		}
	}
	return nil
}

func readDeliverySnapshot(state *model.UploadSession) (deliveryFileSnapshot, error) {
	var snapshot deliveryFileSnapshot
	if err := json.Unmarshal([]byte(state.FilePolicySnapshot), &snapshot); err != nil || snapshot.Version != 1 || snapshot.Name == "" || snapshot.Size < 0 || snapshot.MaxSize < 0 {
		return snapshot, ErrDeliveryFilePolicy
	}
	return snapshot, nil
}

func checkDeliveryFilePolicy(tx *gorm.DB, cfg config.DynamicConfig, state *model.UploadSession, contentType string, head []byte) error {
	if state.DeliveryID == nil || state.Kind == "text" {
		return nil
	}
	snapshot, err := readDeliverySnapshot(state)
	if err != nil {
		return err
	}
	evidence := snapshot.Evidence
	if head != nil {
		value := validator.InspectFileType(head)
		evidence = &value
	}
	return checkDeliverySnapshot(tx, cfg, state, snapshot, contentType, evidence)
}

// Seal only after exact-size validation and inside the publication transaction.
// No file content is persisted here; staged collection members retain enough
// detected-type information to check a later, tighter parent publication policy.
func sealDeliveryFilePolicy(tx *gorm.DB, cfg config.DynamicConfig, state *model.UploadSession, name string, size int64, contentType string, head []byte) error {
	if state.Kind == "text" {
		return nil
	}
	if state.DeliveryID == nil {
		if state.CollectionID == "" || state.FilePolicySnapshot == "" {
			return nil
		}
		snapshot, err := readDeliverySnapshot(state)
		if err != nil {
			return err
		}
		return persistDeliveryTypeEvidence(tx, state, snapshot, validator.InspectFileType(head))
	}
	snapshot, err := readDeliverySnapshot(state)
	if err != nil {
		return err
	}
	if snapshot.Size != size || snapshot.Name != name || (len(head) == 0) != (size == 0) {
		return ErrDeliveryFilePolicy
	}
	evidence := validator.InspectFileType(head)
	if err := checkDeliverySnapshot(tx, cfg, state, snapshot, contentType, &evidence); err != nil {
		return err
	}
	return persistDeliveryTypeEvidence(tx, state, snapshot, evidence)
}

func persistDeliveryTypeEvidence(tx *gorm.DB, state *model.UploadSession, snapshot deliveryFileSnapshot, evidence validator.FileTypeEvidence) error {
	// Retain the MIME inferred from the original filename, not arbitrary client
	// header parameters. The body and declared type were checked before this.
	snapshot.Evidence, snapshot.ContentType = &evidence, validator.DeclaredContentType(snapshot.Name)
	encoded, err := json.Marshal(snapshot)
	if err != nil {
		return err
	}
	return tx.Model(&model.UploadSession{}).Where("id = ?", state.ID).Update("file_policy_snapshot", string(encoded)).Error
}

// A confirmed first chunk also pins its detected type for subsequent writes.
// Only final exact-size validation can move a member to ready for publication.
func rememberDeliveryFileHead(tx *gorm.DB, state *model.UploadSession, head []byte) error {
	if state.DeliveryID == nil && (state.CollectionID == "" || state.FilePolicySnapshot == "") {
		return nil
	}
	snapshot, err := readDeliverySnapshot(state)
	if err != nil {
		return err
	}
	return persistDeliveryTypeEvidence(tx, state, snapshot, validator.InspectFileType(head))
}

func checkStagedDeliveryFilePolicy(tx *gorm.DB, cfg config.DynamicConfig, state *model.UploadSession, name string, size int64) error {
	if state.DeliveryID == nil {
		if state.FilePolicySnapshot == "" {
			return nil
		}
		snapshot, err := readDeliverySnapshot(state)
		if err != nil {
			return err
		}
		if snapshot.Evidence == nil {
			return nil
		}
		if err := validator.ValidateFileEvidence(name, snapshot.ContentType, *snapshot.Evidence, cfg.AllowedFileTypes); err != nil {
			return validator.ErrDisallowedType
		}
		return nil
	}
	snapshot, err := readDeliverySnapshot(state)
	if err != nil {
		return err
	}
	if snapshot.Evidence == nil || snapshot.Name != name || snapshot.Size != size || snapshot.Evidence.Empty != (size == 0) {
		return ErrDeliveryFilePolicy
	}
	return checkDeliverySnapshot(tx, cfg, state, snapshot, snapshot.ContentType, snapshot.Evidence)
}
