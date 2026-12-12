// Package billing cuida do consumo e do limite mensal: o relatório de uso
// do próprio usuário (usage_records, sob RLS) e o limite de gasto da
// organização, cujo gasto do mês vem de org_month_spend(). O engine reserva
// o custo estimado contra esse limite antes de cada chamada ao modelo.
package billing
