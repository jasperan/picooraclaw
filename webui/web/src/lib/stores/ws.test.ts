import { get } from 'svelte/store';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import type * as WsModule from './ws';

type Frame = Record<string, unknown>;

class FakeSocket {
	static CONNECTING = 0;
	static OPEN = 1;
	static CLOSING = 2;
	static CLOSED = 3;
	static all: FakeSocket[] = [];

	readyState = FakeSocket.CONNECTING;
	sent: Frame[] = [];
	onopen: (() => void) | null = null;
	onmessage: ((ev: { data: string }) => void) | null = null;
	onclose: (() => void) | null = null;
	onerror: (() => void) | null = null;

	constructor(public url: string) {
		FakeSocket.all.push(this);
	}

	send(data: string) {
		if (this.readyState !== FakeSocket.OPEN) throw new Error('InvalidStateError: not open');
		this.sent.push(JSON.parse(data));
	}

	close() {
		this.drop();
	}

	open() {
		this.readyState = FakeSocket.OPEN;
		this.onopen?.();
	}

	drop() {
		if (this.readyState === FakeSocket.CLOSED) return;
		this.readyState = FakeSocket.CLOSED;
		this.onclose?.();
	}

	receive(frame: unknown) {
		this.onmessage?.({ data: typeof frame === 'string' ? frame : JSON.stringify(frame) });
	}
}

const current = () => FakeSocket.all[FakeSocket.all.length - 1];
const subscribes = (s: FakeSocket) => s.sent.filter((f) => f.type === 'subscribe');

describe('ws store', () => {
	let ws: typeof WsModule;

	beforeEach(async () => {
		vi.useFakeTimers();
		FakeSocket.all = [];
		vi.stubGlobal('WebSocket', FakeSocket);
		// ws.ts keeps its socket, queue and backoff in module state: every test needs a fresh copy.
		vi.resetModules();
		ws = await import('./ws');
	});

	afterEach(() => {
		vi.useRealTimers();
		vi.unstubAllGlobals();
	});

	it('holds frames sent while connecting and flushes them once open, subscribe first', () => {
		ws.connect();
		ws.subscribe('s1');
		ws.sendMessage('s1', 'hello', 'c1');
		expect(current().sent).toEqual([]);

		current().open();
		const sent = current().sent;
		expect(sent[0]).toMatchObject({ type: 'subscribe', session_id: 's1' });
		const chats = sent.filter((f) => f.type === 'send');
		expect(chats).toEqual([{ type: 'send', session_id: 's1', text: 'hello', client_id: 'c1' }]);
		expect(sent.indexOf(chats[0])).toBeGreaterThan(0);
	});

	it('replays the last subscribe on every new socket', () => {
		ws.connect();
		const first = current();
		first.open();
		ws.subscribe('s1');
		expect(subscribes(first).map((f) => f.session_id)).toEqual(['s1']);

		first.drop();
		vi.advanceTimersByTime(10_000);
		const second = current();
		expect(second).not.toBe(first);
		second.open();
		expect(second.sent[0]).toMatchObject({ type: 'subscribe', session_id: 's1' });
	});

	it('replays the subscribe ahead of chat frames queued while reconnecting', () => {
		ws.connect();
		const first = current();
		first.open();
		ws.subscribe('s1');
		first.drop();
		vi.advanceTimersByTime(10_000);
		const second = current();
		ws.sendMessage('s1', 'typed while reconnecting', 'c9');
		second.open();
		// The bridge refuses a send on a connection that has not subscribed yet.
		expect(second.sent.map((f) => f.type)).toEqual(['subscribe', 'send']);
	});

	it('does not double-subscribe after a failed first attempt', () => {
		ws.connect();
		ws.subscribe('s1'); // queued: the socket is still connecting
		current().drop(); // the attempt dies before opening
		vi.advanceTimersByTime(10_000);
		const retry = current();
		retry.open();
		expect(subscribes(retry)).toHaveLength(1);
	});

	it('ends on the most recent session when subscriptions change while offline', () => {
		ws.connect();
		ws.subscribe('s1');
		ws.subscribe('s2');
		current().open();
		expect(subscribes(current()).at(-1)).toMatchObject({ session_id: 's2' });

		current().drop();
		vi.advanceTimersByTime(10_000);
		current().open();
		expect(subscribes(current()).map((f) => f.session_id)).toEqual(['s2']);
	});

	it('retries with doubling delays capped at 8s, and starts over after a successful open', () => {
		ws.connect();
		for (const delay of [500, 1000, 2000, 4000, 8000, 8000]) {
			const before = FakeSocket.all.length;
			current().drop();
			vi.advanceTimersByTime(delay - 1);
			expect(FakeSocket.all).toHaveLength(before);
			vi.advanceTimersByTime(1);
			expect(FakeSocket.all).toHaveLength(before + 1);
		}
		current().open();
		const before = FakeSocket.all.length;
		current().drop();
		vi.advanceTimersByTime(499);
		expect(FakeSocket.all).toHaveLength(before);
		vi.advanceTimersByTime(1);
		expect(FakeSocket.all).toHaveLength(before + 1);
	});

	it('delivers known event frames and ignores malformed or unknown ones', () => {
		const seen: string[] = [];
		ws.onEvent((e) => seen.push(e.type));
		ws.connect();
		current().open();
		current().receive({ type: 'event', payload: { type: 'message_start', session_id: 's1' } });
		current().receive({ type: 'event', payload: { type: 'token', text: 'x' } });
		current().receive({ type: 'event' });
		current().receive({ type: 'pong' });
		current().receive('not json');
		expect(seen).toEqual(['message_start']);
	});

	it('never opens a second socket while one is connecting or open', () => {
		ws.connect();
		ws.connect();
		expect(FakeSocket.all).toHaveLength(1);
		current().open();
		ws.connect();
		expect(FakeSocket.all).toHaveLength(1);
	});

	it('ignores a late close from a socket that has been replaced', () => {
		ws.connect();
		const first = current();
		first.drop();
		vi.advanceTimersByTime(10_000);
		current().open();
		expect(get(ws.wsConnected)).toBe(true);

		first.onclose?.();
		expect(get(ws.wsConnected)).toBe(true);
		vi.advanceTimersByTime(60_000);
		expect(FakeSocket.all).toHaveLength(2);
	});
});
