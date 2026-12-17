package midtrans

// Outcome adalah arti status Midtrans bagi sistem kita.
type Outcome int

const (
	OutcomeIgnore   Outcome = iota // tidak perlu tindakan
	OutcomePending                 // menunggu pembayaran
	OutcomeSuccess                 // uang diterima -> invoice paid
	OutcomeFailed                  // ditolak/batal/error -> boleh coba bayar lagi
	OutcomeExpired                 // lewat batas waktu
	OutcomeRefunded                // refund/chargeback setelah bayar
)

// Decide memetakan transaction_status + fraud_status (lihat
// docs.midtrans.com/docs/transaction-status-cycle). Sukses hanya jika
// settlement, atau capture dengan fraud_status accept.
func Decide(transactionStatus, fraudStatus string) Outcome {
	switch transactionStatus {
	case "settlement":
		if fraudStatus == "deny" {
			return OutcomeFailed
		}
		return OutcomeSuccess
	case "capture":
		switch fraudStatus {
		case "accept":
			return OutcomeSuccess
		case "deny":
			return OutcomeFailed
		}
		return OutcomePending // "challenge" (versi lama): tunggu keputusan
	case "pending", "authorize":
		return OutcomePending
	case "deny", "cancel", "failure":
		return OutcomeFailed
	case "expire":
		return OutcomeExpired
	case "refund", "partial_refund", "chargeback", "partial_chargeback":
		return OutcomeRefunded
	}
	return OutcomeIgnore
}
