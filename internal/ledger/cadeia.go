package ledger

const (
	// PrazoCancelamentoGratuitoSegundos define 2 horas antes da viagem para cancelar sem taxa.
	PrazoCancelamentoGratuitoSegundos int64 = 2 * 3600
	// PercentualRetencaoTardio retem 20% em cancelamentos tardios para compensar os motoristas.
	PercentualRetencaoTardio int64 = 20
)

type StatusEscrow string

const (
	EscrowTravado   StatusEscrow = "TRAVADO"
	EscrowLiberado  StatusEscrow = "LIBERADO"
	EscrowCancelado StatusEscrow = "CANCELADO"
)
