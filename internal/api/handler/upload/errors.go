package upload

import (
	"context"
	"errors"

	"filecodebox/internal/service"
	"filecodebox/pkg/response"
	"filecodebox/pkg/token"
	"filecodebox/pkg/validator"

	"filecodebox/internal/api/httpx"
)

func Error(c *httpx.Context, err error) {
	status, code := 500, "UPLOAD_TEMPORARY_FAILURE"
	switch {
	case errors.Is(err, service.ErrDeliveryFilePolicyInput):
		status, code = 400, "DELIVERY_FILE_POLICY_INVALID"
	case errors.Is(err, service.ErrDeliveryFilePolicy):
		status, code = 403, "DELIVERY_FILE_POLICY_DENIED"
	case errors.Is(err, service.ErrDeliveryBatchConflict):
		status, code = 409, "DELIVERY_BATCH_CONFLICT"
	case errors.Is(err, service.ErrDeliveryBatchExpired):
		status, code = 410, "DELIVERY_BATCH_EXPIRED"
	case errors.Is(err, service.ErrPublicNote):
		status, code = 400, "PUBLIC_NOTE_INVALID"
	case errors.Is(err, service.ErrCollectionPolicy), errors.Is(err, service.ErrCollectionNotReady):
		status, code = 409, "COLLECTION_POLICY_DENIED"
	case errors.Is(err, service.ErrManagementCredential):
		status, code = 403, "MANAGEMENT_CREDENTIAL_INVALID"
	case errors.Is(err, service.ErrFileNotFound):
		status, code = 404, "UPLOAD_NOT_FOUND"
	case errors.Is(err, token.ErrDeliveryAccessExpired):
		status, code = 401, "DELIVERY_ACCESS_EXPIRED"
	case errors.Is(err, token.ErrDeliveryToken), errors.Is(err, service.ErrDeliveryInvalid):
		status, code = 403, "DELIVERY_INVALID"
	case errors.Is(err, service.ErrDeliverySession):
		status, code = 403, "DELIVERY_SESSION_MISMATCH"
	case errors.Is(err, service.ErrDeliveryBackend):
		status, code = 409, "DELIVERY_BACKEND_UNAVAILABLE"
	case errors.Is(err, service.ErrDeliveryQuota):
		status, code = 409, "DELIVERY_QUOTA_EXHAUSTED"
	case errors.Is(err, service.ErrDeliveryInput):
		status, code = 400, "DELIVERY_INPUT_INVALID"
	case errors.Is(err, service.ErrDeliveryLimit), errors.Is(err, service.ErrDeliveryArchived):
		status, code = 409, "DELIVERY_EDIT_CONFLICT"
	case errors.Is(err, service.ErrUploadBusy):
		status, code = 429, "UPLOAD_BUSY"
		c.Header("Retry-After", "1")
	case errors.Is(err, context.DeadlineExceeded):
		status, code = 408, "UPLOAD_TIMEOUT"
	case errors.Is(err, service.ErrUploadUpgradeRequired):
		status, code = 426, "UPLOAD_PROTOCOL_REQUIRED"
	case errors.Is(err, service.ErrUploadCredential):
		status, code = 403, "UPLOAD_CREDENTIAL_INVALID"
	case errors.Is(err, service.ErrSessionNotFound):
		status, code = 404, "UPLOAD_NOT_FOUND"
	case errors.Is(err, service.ErrUploadExpired):
		status, code = 410, "UPLOAD_EXPIRED"
	case errors.Is(err, service.ErrUploadCancelled):
		status, code = 410, "UPLOAD_CANCELLED"
	case errors.Is(err, service.ErrUploadCompleted):
		status, code = 409, "UPLOAD_ALREADY_READY"
	case errors.Is(err, service.ErrUploadDirectUnavailable):
		status, code = 409, "UPLOAD_DIRECT_UNAVAILABLE"
	case errors.Is(err, service.ErrUploadConflict):
		status, code = 409, "UPLOAD_CONFLICT"
	case errors.Is(err, service.ErrFirstChunkRequired):
		status, code = 409, "UPLOAD_FIRST_CHUNK_REQUIRED"
	case errors.Is(err, service.ErrChunkIncomplete):
		status, code = 409, "UPLOAD_INCOMPLETE"
	case errors.Is(err, service.ErrUploadForbidden), errors.Is(err, service.ErrChunkDisabled), errors.Is(err, service.ErrUploadSizePolicy), errors.Is(err, service.ErrUploadExpiryPolicy), errors.Is(err, service.ErrMaxSaveExceed):
		status, code = 403, "UPLOAD_POLICY_DENIED"
	case errors.Is(err, service.ErrStorageQuotaExceeded):
		status, code = 507, "UPLOAD_QUOTA_EXCEEDED"
	case errors.Is(err, service.ErrChunkTempQuota):
		status, code = 507, "UPLOAD_TEMP_QUOTA_EXCEEDED"
	case errors.Is(err, service.ErrInvalidChunkIndex), errors.Is(err, service.ErrChunkTooLarge), errors.Is(err, service.ErrUploadSizeMismatch):
		status, code = 400, "UPLOAD_SIZE_INVALID"
	case errors.Is(err, validator.ErrDisallowedType), errors.Is(err, validator.ErrExtensionMismatch), errors.Is(err, validator.ErrMimeMismatch):
		status, code = 403, "UPLOAD_TYPE_DENIED"
	}
	body := response.Error(status, err.Error())
	body.ErrorCode = code
	c.JSON(status, body)
}
