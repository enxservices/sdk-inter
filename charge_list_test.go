package intersdk

import (
	"net/http"
	"testing"
)

// chargeListAnswer is how Inter listed charge 18176 on 2026-12-10: paid by boleto, with what it
// received among the charge's fields.
const chargeListAnswer = `{"totalPaginas":1,"totalElementos":1,"tamanhoPagina":1000,"primeiraPagina":true,"ultimaPagina":true,"numeroDeElementos":1,
"cobrancas":[{"cobranca":{"codigoSolicitacao":"cob-18176","seuNumero":"18176","dataEmissao":"2026-11-25","valorNominal":"94.90","dataVencimento":"2026-12-05",
"tipoCobranca":"SIMPLES","situacao":"RECEBIDO","dataSituacao":"2026-12-10","valorTotalRecebido":"94.90","origemRecebimento":"BOLETO","pagador":{"nome":"x","cpfCnpj":"y"}}}]}`

func TestGetChargeList(t *testing.T) {
	var asked map[string][]string
	f := &fakeInter{pageSize: 20}
	srv := newFakeInterWith(t, f, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/cobranca/v3/cobrancas" {
			return false
		}
		asked = r.URL.Query()
		_, _ = w.Write([]byte(chargeListAnswer))
		return true
	})

	payment, received, page, size, sortBy := ChargeListByPayment, string(ChargeStatusPaid), 0, 1000, "PAGADOR"
	from, to := "2026-12-03", "2026-12-10"
	list, err := srv.GetChargeList(QueryParamChargeList{InitialDate: &from, FinalDate: &to, FilterDataPor: &payment, Status: &received, CurrentPage: &page, ItemPerPage: &size, SortBy: &sortBy})
	if err != nil {
		t.Fatal(err)
	}

	// Inter ignores a parameter it does not know and falls back to its default: a misspelt date
	// filter lists by due date, so a late invoice paid this week would be missing.
	for name, want := range map[string]string{"filtrarDataPor": "PAGAMENTO", "situacao": "RECEBIDO", "paginacao.paginaAtual": "0", "paginacao.itensPorPagina": "1000", "ordenarPor": "PAGADOR", "dataInicial": from, "dataFinal": to} {
		if got := firstOf(asked[name]); got != want {
			t.Errorf("%s = %q, want %q (query %v)", name, got, want, asked)
		}
	}

	got := list.Charges[0].Charge
	if got.SolicitationCode != "cob-18176" || got.YourNumber != "18176" || got.TotalAmountReceived != "94.90" || got.SourceReceived != SourceReceivedBoleto {
		t.Fatalf("charge = %+v", got)
	}
}

func firstOf(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}
