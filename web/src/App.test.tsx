import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'
import App from './App'
import { SnapshotClient, createEmptySnapshot } from './data/api'
import { describeSchedule, scheduleCapabilityHint } from './lib/time'

describe('App', () => {
  afterEach(() => {
    window.location.hash = ''
    cleanup()
  })

  it('shows the dashboard and switches to agents', async () => {
    const client = {
      load: vi.fn().mockResolvedValue(createEmptySnapshot()),
      refreshWithLiveFallback: vi.fn().mockImplementation(async (previous) => previous),
      subscribe: vi.fn().mockReturnValue(() => {}),
      createMonitor: vi.fn(),
      createTask: vi.fn(),
    }
    render(<App apiClient={client} />)

    expect(await screen.findByText('Ops console')).toBeInTheDocument()
    expect(screen.getByText('Agents')).toBeInTheDocument()

    fireEvent.click(screen.getByRole('link', { name: /Agents.*fleet view/i }))

    expect(await screen.findByText('Fleet')).toBeInTheDocument()
    expect(screen.getByText('0 nodes')).toBeInTheDocument()
  })

  it('posts monitor and task mutations to the host API', async () => {
    const fetchImpl = vi
      .fn()
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ id: 'mon-live', name: 'Docs' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      )
      .mockResolvedValueOnce(
        new Response(JSON.stringify({ id: 'task-live', name: 'Cleanup' }), {
          status: 200,
          headers: { 'Content-Type': 'application/json' },
        }),
      )

    const client = new SnapshotClient({ baseUrl: 'http://localhost:8080', fetchImpl })

    await expect(
      client.createMonitor({
        name: 'Docs',
        type: 'http',
        target: 'https://docs.example.com',
        schedule: '*/1 * * * *',
        agentId: 'agent-01',
        threshold: 1200,
      }),
    ).resolves.toEqual({ id: 'mon-live', name: 'Docs' })

    await expect(
      client.createTask({
        name: 'Cleanup',
        agentId: 'agent-03',
        command: 'cleanup --older-than=7d',
        schedule: 'manual',
        timeoutSec: 30,
      }),
    ).resolves.toEqual({ id: 'task-live', name: 'Cleanup' })

    expect(fetchImpl).toHaveBeenNthCalledWith(
      1,
      'http://localhost:8080/api/monitors',
      expect.objectContaining({
        method: 'POST',
        credentials: 'include',
        headers: expect.objectContaining({
          Accept: 'application/json',
          'Content-Type': 'application/json',
        }),
        body: JSON.stringify({
          name: 'Docs',
          type: 'http',
          target: 'https://docs.example.com',
          schedule: '*/1 * * * *',
          agentId: 'agent-01',
          threshold: 1200,
          agent_id: 'agent-01',
        }),
      }),
    )

    expect(fetchImpl).toHaveBeenNthCalledWith(
      2,
      'http://localhost:8080/api/tasks',
      expect.objectContaining({
        method: 'POST',
        credentials: 'include',
        headers: expect.objectContaining({
          Accept: 'application/json',
          'Content-Type': 'application/json',
        }),
        body: JSON.stringify({
          name: 'Cleanup',
          agentId: 'agent-03',
          command: 'cleanup --older-than=7d',
          schedule: 'manual',
          timeoutSec: 30,
          agent_id: 'agent-03',
          timeout_sec: 30,
        }),
      }),
    )
  })

  it('updates live status from ws/app events', async () => {
    let listener: { onEvent: (event: { type: string; payload: Record<string, unknown> }) => void; onStatus?: (state: string) => void } | null = null
    const client = {
      load: vi.fn().mockResolvedValue(createEmptySnapshot()),
      refreshWithLiveFallback: vi.fn().mockImplementation(async (previous) => ({
        ...previous,
        updatedAt: '2026-03-28T12:00:00Z',
      })),
      subscribe: vi.fn().mockImplementation((nextListener) => {
        listener = nextListener
        nextListener.onStatus?.('connected')
        return () => {}
      }),
      createMonitor: vi.fn(),
      createTask: vi.fn(),
    }

    render(<App apiClient={client} />)

    expect(await screen.findByText('connected')).toBeInTheDocument()

    act(() => {
      listener?.onEvent({ type: 'agent.update', payload: { agent_id: 'agent-01' } })
    })

    await waitFor(() => expect(client.refreshWithLiveFallback).toHaveBeenCalled())
    expect(screen.getByText(/Live agent.update/i)).toBeInTheDocument()
    expect(screen.getByText(/Updated 12:00:00/)).toBeInTheDocument()
  })

  it('renders empty snapshot when api calls fail without auth error', async () => {
    const client = new SnapshotClient({
      baseUrl: 'http://localhost:7777',
      fetchImpl: vi.fn().mockRejectedValue(new Error('offline')),
    })

    const snapshot = await client.load()

    expect(snapshot.agents.length).toBe(0)
    expect(snapshot.settings.apiMode).toBe('live')
  })

  it('loads users from /api/users', async () => {
    const fetchImpl = vi.fn().mockImplementation((input: RequestInfo | URL) => {
      const url = String(input)

      if (url.endsWith('/api/auth/me')) {
        return Promise.resolve(
          new Response(JSON.stringify({ username: 'admin', role: 'admin' }), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        )
      }

      if (url.endsWith('/api/users')) {
        return Promise.resolve(
          new Response(JSON.stringify([{ id: 7, username: 'alice', role: 'viewer', createdAt: '2026-03-28T01:00:00Z' }]), {
            status: 200,
            headers: { 'Content-Type': 'application/json' },
          }),
        )
      }

      return Promise.resolve(new Response('{}', { status: 200, headers: { 'Content-Type': 'application/json' } }))
    })

    const client = new SnapshotClient({ baseUrl: 'http://localhost:8080', fetchImpl })
    const snapshot = await client.load()

    expect(snapshot.users).toEqual([{ id: 7, username: 'alice', role: 'viewer', createdAt: '2026-03-28T01:00:00Z' }])
    expect(snapshot.settings.apiMode).toBe('live')
  })

  it('describes supported schedules in the console', () => {
    expect(describeSchedule('')).toBe('manual')
    expect(describeSchedule('every:5m')).toBe('every 5m')
    expect(describeSchedule('*/1 * * * *')).toBe('cron */1 * * * *')
    expect(scheduleCapabilityHint()).toContain('manual, every:<duration>, and cron subsets')
  })

  it('posts logout to the host API', async () => {
    const fetchImpl = vi.fn().mockResolvedValue(
      new Response(JSON.stringify({ ok: true }), {
        status: 200,
        headers: { 'Content-Type': 'application/json' },
      }),
    )

    const client = new SnapshotClient({ baseUrl: 'http://localhost:8080', fetchImpl })
    await expect(client.logout()).resolves.toBe(true)

    expect(fetchImpl).toHaveBeenCalledWith(
      'http://localhost:8080/api/auth/logout',
      expect.objectContaining({
        method: 'POST',
        credentials: 'include',
        headers: expect.objectContaining({
          Accept: 'application/json',
          'Content-Type': 'application/json',
        }),
        body: JSON.stringify({}),
      }),
    )
  })

  it('signs out from settings and falls back to empty snapshot', async () => {
    window.location.hash = '#/settings'

    const client = {
      load: vi.fn().mockResolvedValue(createEmptySnapshot()),
      refreshWithLiveFallback: vi.fn().mockImplementation(async (previous) => previous),
      subscribe: vi.fn().mockReturnValue(() => {}),
      createMonitor: vi.fn(),
      createTask: vi.fn(),
      logout: vi.fn().mockResolvedValue(true),
    }

    render(<App apiClient={client} />)
    
    // ensure signed-in state is active after load
    expect(await screen.findByText('signed-in')).toBeInTheDocument()

    const usersPanel = screen.getAllByText('Console users')[0].closest('article')
    expect(usersPanel).not.toBeNull()
    const identityPanel = screen.getAllByText('Console identity')[0].closest('article')
    expect(identityPanel).not.toBeNull()
    fireEvent.click(within(identityPanel as HTMLElement).getByRole('button', { name: /^Sign out$/i }))

    await waitFor(() => expect(client.logout).toHaveBeenCalled())
    
    // Since we now render a LoginView on sign out, we should look for the login form elements
    expect(await screen.findByText('ZigProbe Login')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: /^Sign In/i })).toBeInTheDocument()
  })
})
