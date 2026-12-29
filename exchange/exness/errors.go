package exness

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// The error codes of the API (field code of an error response): parsed by
// their number, never by their description.
const (
	CodeSystemRateLimit           = 1
	CodeSystemUnavailable         = 2
	CodeSystemInternal            = 3
	CodeInvalidAPIKey             = 1000
	CodeInvalidSignature          = 1001
	CodePermissionDenied          = 1002
	CodeAuthRateLimit             = 1003
	CodeAccountNotFound           = 2000
	CodeAccountDisabled           = 2001
	CodeAccountCloseOnly          = 2002
	CodeRequestInvalid            = 3000
	CodeRequestInvalidParameters  = 3001
	CodeRequestInvalidPrice       = 3002
	CodeRequestOrderNotFound      = 3012
	CodeRequestPositionNotFound   = 3013
	CodeRequestOperationNotFound  = 3014
	CodeRequestRateLimit          = 3015
	CodeInstrumentNotFound        = 4000
	CodeMarketTradeDisabled       = 4001
	CodeMarketCloseOnly           = 4002
	CodeMarketSessionClosed       = 4003
	CodeMarketNoQuotes            = 4004
	CodeTradingInvalidVolume      = 5000
	CodeTradingVolumeTooSmall     = 5001
	CodeTradingVolumeTooLarge     = 5002
	CodeTradingInvalidVolumeStep  = 5003
	CodeTradingInvalidPriceLevels = 5005
	CodeTradingInsufficientMargin = 5006
	CodeExecutionRequote          = 6000
	CodeExecutionRejected         = 6001
)

// APIError is an error answered by the API: its HTTP status and, when it
// answered the JSON of the API, its code, name and description. An edge
// denial (an HTML or text page, eg: of Cloudflare) has no code: Edge says so.
type APIError struct {
	Status      int
	Code        int
	Name        string
	Description string
	// Edge is a denial by the edge of the network, not by the API: never
	// retried, see the support of Exness with Ray ID and UTC time.
	Edge bool
	// Operation is what was asked, eg: GET /v1/trading/access-point.
	Operation string
}

func (e *APIError) Error() string {
	switch {
	case e.Edge:
		return fmt.Sprintf("exness: %s: HTTP %d denied by the edge of the network (not the API)", e.Operation, e.Status)
	case e.Name != "":
		return fmt.Sprintf("exness: %s: HTTP %d %s (%d): %s", e.Operation, e.Status, e.Name, e.Code, e.Description)
	}
	return fmt.Sprintf("exness: %s: HTTP %d", e.Operation, e.Status)
}

// PermissionDenied tells a 1002: the key lacks the scope or the account, or
// its IP isn't allowed. Never retried.
func (e *APIError) PermissionDenied() bool { return e.Code == CodePermissionDenied }

// Auth tells an error of the credentials or of their permissions: never
// retried, the account configuration to check.
func (e *APIError) Auth() bool {
	switch e.Code {
	case CodeInvalidAPIKey, CodeInvalidSignature, CodePermissionDenied:
		return true
	}
	return e.Edge || e.Status == http.StatusUnauthorized
}

// Transient tells an unavailability retried with a backoff for a read, or a
// mutating request with the same idempotency key: 2, 3 and a 503 or 500
// without a code. The rate limits are not: they wait for the window.
func (e *APIError) Transient() bool {
	switch e.Code {
	case CodeSystemUnavailable, CodeSystemInternal:
		return true
	case 0:
		return !e.Edge && (e.Status == http.StatusServiceUnavailable || e.Status == http.StatusInternalServerError ||
			e.Status == http.StatusBadGateway || e.Status == http.StatusGatewayTimeout)
	}
	return false
}

// RateLimited tells a refusal by a rate limit.
func (e *APIError) RateLimited() bool {
	switch e.Code {
	case CodeSystemRateLimit, CodeAuthRateLimit, CodeRequestRateLimit:
		return true
	}
	return e.Code == 0 && e.Status == http.StatusTooManyRequests
}

// errorBody is the JSON of an error of the API; an edge denial may answer the
// one of Cloudflare.
type errorBody struct {
	Code            *int   `json:"code"`
	ErrorMessage    string `json:"error_message"`
	Description     string `json:"description"`
	CloudflareError bool   `json:"cloudflare_error"`
}

// parseError reads the error of an answer of status status and body body.
func parseError(operation string, status int, contentType string, body []byte) *APIError {
	err := &APIError{Status: status, Operation: operation}
	var parsed errorBody
	if strings.Contains(contentType, "json") && json.Unmarshal(body, &parsed) == nil {
		switch {
		case parsed.CloudflareError:
			err.Edge = true
		case parsed.Code != nil:
			err.Code, err.Name, err.Description = *parsed.Code, parsed.ErrorMessage, parsed.Description
		}
		return err
	}
	// an HTML or text page: a denial before the API, eg: a 403 of the edge
	if status == http.StatusForbidden || status == http.StatusUnauthorized {
		err.Edge = true
	}
	return err
}

// AsAPIError returns the APIError in err.
func AsAPIError(err error) (*APIError, bool) {
	var apiErr *APIError
	ok := errors.As(err, &apiErr)
	return apiErr, ok
}

// Guidance returns what to check for an error, in the words of the dashboard:
// "" for none known. A 1002 on the discovery is the scope of the key.
func Guidance(err error) string {
	apiErr, ok := AsAPIError(err)
	if !ok {
		return ""
	}
	switch {
	case apiErr.Edge:
		return "Acesso negado pela borda da rede da Exness, não pela API: não repita; fale com o suporte da Exness " +
			"informando o Ray ID e o horário em UTC."
	case apiErr.Code == CodePermissionDenied:
		return "Permissão negada (1002): confira na Exness se a API key tem o escopo Trading — Read-only para leitura " +
			"ou Full Access para negociar — e se esta conta de negociação está vinculada à key; confira também a " +
			"restrição de IP. Os escopos Partnership e Transfers não dão acesso a Trading."
	case apiErr.Code == CodeInvalidAPIKey:
		return "API key inválida (1000): confira o identificador (exnsk-...), se a key está ativa e se a conta está " +
			"vinculada a ela."
	case apiErr.Code == CodeInvalidSignature:
		return "Assinatura recusada (1001): confira se a chave privada corresponde à API key e se o relógio do " +
			"servidor está certo."
	case apiErr.Code == CodeAccountNotFound:
		return "Conta não encontrada (2000): confira o número da conta e se ela está vinculada à API key."
	case apiErr.Code == CodeAccountDisabled:
		return "Conta desativada (2001): nenhuma ordem nova é enviada."
	case apiErr.Code == CodeAccountCloseOnly || apiErr.Code == CodeMarketCloseOnly:
		return "Conta ou ativo só para encerramento: nenhuma posição nova é aberta."
	case apiErr.RateLimited():
		return "Limite de requisições da Exness atingido: aguarde a janela antes de tentar de novo."
	case apiErr.Transient():
		return "Exness temporariamente indisponível: tente de novo em instantes."
	}
	return ""
}
