package intersdk

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	types2 "github.com/enxservices/sdk-inter/internal/types"
)

type Notification struct {
	WebHookUrl       string           `json:"webhookUrl"`
	Payload          []WebhookPayload `json:"payload"`
	Tries            int              `json:"numeroTentativa"`
	NotificationTime time.Time        `json:"dataHoraDisparo"`
	Send             bool             `json:"sucesso"`
	HttpStatusCode   int              `json:"httpStatus"`
	ErrorMessage     string           `json:"mensagemErro"`
}

type CreateWebhook struct {
	WebhookUrl string `json:"webhookUrl"`
}

type WebhookPayload struct {
	RequestCode         string       `json:"codigoSolicitacao"`
	YourNumber          string       `json:"seuNumero"`
	Status              ChargeStatus `json:"situacao"`
	StatusDateTime      string       `json:"dataHoraSituacao"`
	TotalReceivedAmount *string      `json:"valorTotalRecebido,omitempty"`
	ReceivingSource     *string      `json:"origemRecebimento,omitempty"`
	OurNumber           string       `json:"nossoNumero"`
	Barcode             string       `json:"codigoBarras"`
	DigitableLine       string       `json:"linhaDigitavel"`
	TxID                string       `json:"txid"`
	PixCopyPaste        string       `json:"pixCopiaECola"`
}

type Webhook struct {
	WebhookUrl string    `json:"webhookUrl"`
	CreatedAt  time.Time `json:"criacao"`
	UpdatedAt  time.Time `json:"atualizacao"`
}

type WebhookError struct {
	Title      string       `json:"title"`
	StatusCode int          `json:"status"`
	Detail     string       `json:"detail"`
	Violations []Violations `json:"violacoes"`
}

func (e WebhookError) String() string {
	var violationsStr strings.Builder
	for _, v := range e.Violations {
		violationsStr.WriteString(fmt.Sprintf("Reason: %s, Property: %s, Value: %s\n", v.Reason, v.Property, v.Value))
	}

	return fmt.Sprintf(
		"Title: %s\nStatusCode: %d\nDetail: %s\nViolations:\n%s",
		e.Title, e.StatusCode, e.Detail, violationsStr.String(),
	)
}

type Violations struct {
	Reason   string `json:"razao"`
	Property string `json:"propriedade"`
	Value    string `json:"valor"`
}

// Queries filters the callbacks Inter sent. StartDate and EndDate are required.
//
// Page and SizePage are sent as Inter documents them (paginaAtual, itensPorPagina), but in
// production Inter answered every page with the same first 20 callbacks (2026-12-10). To read
// a whole period, use GetCallbacks.
type Queries struct {
	StartDate        time.Time
	EndDate          time.Time
	Page             *int
	SizePage         *int
	SolicitacionCode *string
}

type CallBackSend struct {
	TotalItems int            `json:"totalElementos"`
	TotalPages int            `json:"totalPaginas"`
	FirstPage  bool           `json:"primeiraPagina"`
	LastPage   bool           `json:"ultimaPagina"`
	Data       []Notification `json:"data"`
}

func (i inter) CreateWebhook(webhookUrl string) error {
	token, err := i.Oauth.GetAccessToken(types2.BoletoCobrancaWrite)
	if err != nil {
		return err
	}

	payload := CreateWebhook{
		WebhookUrl: webhookUrl,
	}

	jsonData, err := json.Marshal(payload)

	if err != nil {
		return err
	}

	res, err := sendRequest(i.client, http.MethodPut, fmt.Sprintf("%s/%s", i.BaseURL, types2.CobWebHookUrl), token, jsonData)
	if err != nil {
		return err
	}
	defer res.Body.Close()

	if res.StatusCode >= 400 {
		return fmt.Errorf("falha ao criar webhook: %+v", res)
	}

	return nil
}

func (i inter) GetWebhook() (*Webhook, error) {
	token, err := i.Oauth.GetAccessToken(types2.BoletoCobrancaRead)
	if err != nil {
		return nil, err
	}

	res, err := sendRequest(i.client, http.MethodGet, fmt.Sprintf("%s/%s", i.BaseURL, types2.CobWebHookUrl), token, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	if res.StatusCode != 200 {
		return nil, errors.New("no webhooks exists")
	}

	resBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	var webhook Webhook
	if err := json.Unmarshal(resBody, &webhook); err != nil {
		return nil, err
	}

	return &webhook, nil
}

func (i inter) DeleteWebhook() (*WebhookError, error) {
	token, err := i.Oauth.GetAccessToken(types2.BoletoCobrancaWrite)
	if err != nil {
		return nil, err
	}

	res, err := sendRequest(i.client, http.MethodDelete, fmt.Sprintf("%s/%s", i.BaseURL, types2.CobWebHookUrl), token, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	if res.StatusCode != 204 {
		resBody, err := io.ReadAll(res.Body)
		if err != nil {
			return nil, err
		}

		var WebhookError WebhookError
		if err := json.Unmarshal(resBody, &WebhookError); err != nil {
			return nil, err
		}

		return &WebhookError, errors.New("could not delete webhook")
	}

	return nil, nil
}

// callbackTimeLayout is the only date format Inter accepts in dataHoraInicio and dataHoraFim.
const callbackTimeLayout = "2006-01-02T15:04:05.000-07:00"

// errTooManyRequests is Inter's 429: too many requests in a short time.
var errTooManyRequests = errors.New("inter: too many requests")

// sleep pauses between requests; replaced in tests.
var sleep = time.Sleep

// GetAllCallbackSend asks Inter, in one request, for the webhook callbacks it sent between
// StartDate and EndDate: when, how many tries, and whether our endpoint accepted them. Inter
// answers at most 20 of them; TotalItems says how many there were.
func (i inter) GetAllCallbackSend(queries Queries) (*CallBackSend, error) {
	token, err := i.Oauth.GetAccessToken(types2.BoletoCobrancaRead)
	if err != nil {
		return nil, err
	}

	baseUrl, err := url.Parse(fmt.Sprintf("%s/%s", i.BaseURL, types2.CobWebHookUrlCallbacks))
	if err != nil {
		return nil, err
	}

	params := url.Values{}
	params.Add("dataHoraInicio", queries.StartDate.Format(callbackTimeLayout))
	params.Add("dataHoraFim", queries.EndDate.Format(callbackTimeLayout))

	if queries.Page != nil {
		params.Add("paginaAtual", fmt.Sprintf("%d", *queries.Page))
	}
	if queries.SizePage != nil {
		params.Add("itensPorPagina", fmt.Sprintf("%d", *queries.SizePage))
	}
	if queries.SolicitacionCode != nil {
		params.Add("codigoSolicitacao", *queries.SolicitacionCode)
	}

	baseUrl.RawQuery = params.Encode()

	res, err := sendRequest(i.client, http.MethodGet, baseUrl.String(), token, nil)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()

	resBody, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}

	if res.StatusCode == http.StatusTooManyRequests {
		return nil, errTooManyRequests
	}

	if res.StatusCode != 200 {
		var webhookUrlError WebhookError
		if err := json.Unmarshal(resBody, &webhookUrlError); err != nil {
			return nil, fmt.Errorf("callbacks (%d): %s", res.StatusCode, resBody)
		}
		return nil, errors.New(webhookUrlError.String())
	}

	var callbackSend CallBackSend
	if err := json.Unmarshal(resBody, &callbackSend); err != nil {
		return nil, err
	}

	return &callbackSend, nil
}

// GetCallbacks returns every webhook callback Inter sent between from and to, of one charge
// when solicitationCode is set. Inter answers at most 20 callbacks a request and ignores
// pagination, so a period with more is split in halves until each part fits; Inter sends a
// day's cleared boletos within the same minute. It pauses between requests, and waits when
// Inter says there were too many.
func (i inter) GetCallbacks(from, to time.Time, solicitationCode string) ([]Notification, error) {
	if to.Before(from) {
		return nil, fmt.Errorf("callbacks: %s is before %s", to.Format(callbackTimeLayout), from.Format(callbackTimeLayout))
	}

	var code *string
	if solicitationCode != "" {
		code = &solicitationCode
	}

	var all []Notification
	var read func(from, to time.Time) error
	read = func(from, to time.Time) error {
		page, err := i.callbacksPolitely(Queries{StartDate: from, EndDate: to, SolicitacionCode: code})
		if err != nil {
			return err
		}

		// Inter's dates go to the millisecond: a period that cannot be split any further is read
		// as far as Inter lets it.
		if page.TotalItems > len(page.Data) && to.Sub(from) > time.Millisecond {
			mid := from.Add(to.Sub(from) / 2).Truncate(time.Millisecond)
			if err := read(from, mid); err != nil {
				return err
			}
			return read(mid.Add(time.Millisecond), to)
		}

		all = append(all, page.Data...)
		return nil
	}

	if err := read(from, to); err != nil {
		return nil, err
	}

	return all, nil
}

// callbacksPolitely asks for one page of callbacks after a short pause, and waits and asks
// again, a few times, when Inter refuses for too many requests.
func (i inter) callbacksPolitely(queries Queries) (*CallBackSend, error) {
	const tries = 5
	for try := 1; ; try++ {
		sleep(2 * time.Second)

		page, err := i.GetAllCallbackSend(queries)
		if errors.Is(err, errTooManyRequests) && try < tries {
			sleep(30 * time.Second)
			continue
		}

		return page, err
	}
}
