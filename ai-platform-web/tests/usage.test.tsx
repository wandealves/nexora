import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { monthRange, UsagePage } from '../src/features/usage/UsagePage'
import { fakeFetch, json } from './fakeApi'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const org = (extra: Record<string, unknown> = {}) => ({
  id: 'o1',
  name: 'Empresa',
  slug: 'empresa',
  created_at: '',
  month_spend_usd: '12.500000',
  ...extra,
})
const usage = (groupBy: string) => ({
  from: '2026-12-01',
  to: '2026-12-11',
  group_by: groupBy,
  items: [{ key: 'a1', label: 'Atendente', runs: 3, input_tokens: 1200, output_tokens: 300, cost_usd: '0.350000' }],
  totals: { key: 'total', runs: 3, input_tokens: 1200, output_tokens: 300, cost_usd: '0.350000' },
})

describe('UsagePage', () => {
  it('começa no mês corrente em UTC', () => {
    expect(monthRange(new Date('2026-12-11T23:30:00Z'))).toEqual({ from: '2026-12-01', to: '2026-12-11' })
  })

  it('mostra o consumo agrupado e o gasto da organização', async () => {
    const fn = fakeFetch({
      'GET /api/v1/usage': (req) => json(200, usage(new URL(req.url).searchParams.get('group_by') ?? 'agent')),
      'GET /api/v1/organization': () => json(200, org()),
    })
    render(<UsagePage isOwner={false} />)
    expect(await screen.findByText('Atendente')).toBeDefined()
    expect(screen.getByTestId('usage-total').textContent).toContain('0,35')
    expect((await screen.findByTestId('budget-summary')).textContent).toContain('sem limite mensal')
    expect(screen.queryByRole('button', { name: 'Definir limite' })).toBeNull()
    expect(screen.getByText('Só o dono da organização altera o limite.')).toBeDefined()

    fireEvent.change(screen.getByLabelText('Agrupar por'), { target: { value: 'model' } })
    await waitFor(() =>
      expect(fn.mock.calls.some(([url]) => String(url).includes('group_by=model'))).toBe(true),
    )
  })

  it('o dono define, vê o limite estourado e remove', async () => {
    let current = org()
    const bodies: unknown[] = []
    fakeFetch({
      'GET /api/v1/usage': () => json(200, usage('agent')),
      'GET /api/v1/organization': () => json(200, current),
      'PATCH /api/v1/organization': async (req) => {
        const body = (await req.json()) as { monthly_budget_usd: string | null }
        bodies.push(body)
        if (body.monthly_budget_usd === 'abc') {
          return json(400, {
            type: 'about:blank',
            title: 'Bad Request',
            status: 400,
            code: 'validation_failed',
            detail: 'Verifique os campos informados.',
            errors: [{ field: 'monthly_budget_usd', message: 'use um valor em dólares, como 50 ou 49.90' }],
          })
        }
        current = body.monthly_budget_usd === null ? org() : org({ monthly_budget_usd: '10.00' })
        return json(200, current)
      },
    })
    render(<UsagePage isOwner />)
    fireEvent.click(await screen.findByRole('button', { name: 'Definir limite' }))
    const input = screen.getByLabelText('Limite mensal (US$)')
    fireEvent.change(input, { target: { value: 'abc' } })
    fireEvent.click(screen.getByRole('button', { name: 'Salvar' }))
    expect(await screen.findByText('use um valor em dólares, como 50 ou 49.90')).toBeDefined()

    fireEvent.change(input, { target: { value: '10,00' } })
    fireEvent.click(screen.getByRole('button', { name: 'Salvar' }))
    expect(await screen.findByText(/Limite atingido/)).toBeDefined()
    expect(screen.getByRole('meter').getAttribute('aria-valuenow')).toBe('100')
    expect(bodies[1]).toEqual({ monthly_budget_usd: '10.00' })

    fireEvent.click(screen.getByRole('button', { name: 'Alterar limite' }))
    fireEvent.click(screen.getByRole('button', { name: 'Remover limite' }))
    await waitFor(() => expect(screen.getByTestId('budget-summary').textContent).toContain('sem limite mensal'))
    expect(bodies[2]).toEqual({ monthly_budget_usd: null })
  })
})
