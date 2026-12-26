<script lang="ts">
	import { onMount } from 'svelte';
	import Sidebar from '$lib/components/Sidebar.svelte';
	import MessageBubble from '$lib/components/MessageBubble.svelte';
	import Composer from '$lib/components/Composer.svelte';
	import MemoryDrawer from '$lib/components/MemoryDrawer.svelte';
	import LoginForm from '$lib/components/LoginForm.svelte';
	import { currentSession } from '$lib/stores/session';
	import { messagesBySession, appendUserMessage, applyEvent } from '$lib/stores/messages';
	import {
		connect,
		subscribe as wsSubscribe,
		sendMessage,
		onEvent,
		wsConnected
	} from '$lib/stores/ws';

	let needsLogin = $state(false);
	let memoryOpen = $state(false);
	let ready = $state(false);
	let sidebarOpen = $state(false);
	let appStarted = false;
	let cleanupFns: Array<() => void> = [];

	onMount(() => {
		// Svelte's onMount only allows a synchronous cleanup return; an `async`
		// callback would resolve to Promise<() => void>, which the runtime
		// can't unwrap. Run the auth probe as a fire-and-forget, register the
		// keydown listener synchronously, and return its cleanup directly.
		void (async () => {
			try {
				const probe = await fetch('/api/sessions');
				if (probe.status === 401) {
					needsLogin = true;
					return;
				}
			} catch {
				// Network error — still try to init; ws reconnect will retry.
			}
			initApp();
		})();

		const onKey = (e: KeyboardEvent) => {
			if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
				e.preventDefault();
				memoryOpen = true;
			}
		};
		window.addEventListener('keydown', onKey);
		return () => {
			window.removeEventListener('keydown', onKey);
			for (const cleanup of cleanupFns) cleanup();
			cleanupFns = [];
			appStarted = false;
		};
	});

	function initApp() {
		if (appStarted) return;
		appStarted = true;
		ready = true;
		connect();
		cleanupFns.push(
			onEvent((e) => {
				if (e.session_id) applyEvent(e.session_id, e);
			})
		);
		cleanupFns.push(
			currentSession.subscribe((sid) => {
				if (sid) wsSubscribe(sid);
			})
		);
	}

	function onLoginSuccess() {
		needsLogin = false;
		initApp();
	}

	function handleSend(text: string) {
		const sid = $currentSession;
		const clientId = appendUserMessage(sid, text);
		sendMessage(sid, text, clientId);
	}

	const messages = $derived($messagesBySession[$currentSession] ?? []);
	const isEmpty = $derived(messages.length === 0);
</script>

{#if needsLogin}
	<LoginForm onSuccess={onLoginSuccess} />
{:else if ready}
	<div class="app" data-sidebar-open={sidebarOpen}>
		<Sidebar />
		<main>
			<header class="topbar">
				<button
					class="menu-btn"
					onclick={() => (sidebarOpen = !sidebarOpen)}
					aria-label="Toggle sidebar"
				>
					<svg
						viewBox="0 0 16 16"
						width="14"
						height="14"
						fill="none"
						stroke="currentColor"
						stroke-width="1.5"
						aria-hidden="true"
					>
						<path d="M2.5 4.5h11M2.5 8h11M2.5 11.5h11" stroke-linecap="round" />
					</svg>
				</button>

				<div class="left">
					<span class="conn-pill" data-ok={$wsConnected}>
						<span class="conn-dot"></span>
						<span class="conn-label">{$wsConnected ? 'live' : 'offline'}</span>
					</span>
					<span class="divider" aria-hidden="true"></span>
					<span class="session-label">session</span>
					<span class="session-id">{$currentSession}</span>
				</div>

				<div class="right">
					<button class="mem-btn" onclick={() => (memoryOpen = true)}>
						<svg
							viewBox="0 0 16 16"
							width="13"
							height="13"
							fill="none"
							stroke="currentColor"
							stroke-width="1.5"
							aria-hidden="true"
						>
							<circle cx="7" cy="7" r="4.25" />
							<path d="M10.25 10.25L13 13" stroke-linecap="round" />
						</svg>
						<span>Memory</span>
						<kbd>⌘K</kbd>
					</button>
				</div>
			</header>

			<section class="feed-wrap">
				<div class="feed" aria-live="polite">
					{#if isEmpty}
						<div class="welcome">
							<div class="welcome-mark" aria-hidden="true">
								<span class="claw"></span>
								<span class="claw"></span>
								<span class="claw"></span>
							</div>
							<h1>No messages yet</h1>
							<p>Tool calls and memory hits stream here as the agent works.</p>
							<div class="suggestions">
								{#each [
									'Summarize recent memory about database migrations',
									"Compare today's Oracle ADW usage to last week",
									'Draft a rollout for the new vector index'
								] as prompt (prompt)}
									<button class="suggestion" onclick={() => handleSend(prompt)}>
										<span>{prompt}</span>
										<svg
											viewBox="0 0 16 16"
											width="14"
											height="14"
											fill="none"
											stroke="currentColor"
											stroke-width="1.5"
											aria-hidden="true"
										>
											<path
												d="M2 8h11M9 4l4 4-4 4"
												stroke-linecap="round"
												stroke-linejoin="round"
											/>
										</svg>
									</button>
								{/each}
							</div>
						</div>
					{:else}
						{#each messages as msg (msg.id)}
							<MessageBubble {msg} />
						{/each}
					{/if}
				</div>
			</section>

			<Composer onSend={handleSend} />
		</main>
		<MemoryDrawer open={memoryOpen} onClose={() => (memoryOpen = false)} />
	</div>
{/if}

<style>
	.app {
		display: grid;
		grid-template-columns: auto 1fr;
		min-height: 100dvh;
		height: 100dvh;
	}

	main {
		display: flex;
		flex-direction: column;
		min-width: 0;
		min-height: 0;
		background: transparent;
	}

	.topbar {
		display: flex;
		align-items: center;
		gap: 12px;
		height: 56px;
		padding: 0 20px;
		border-bottom: 1px solid var(--border);
		background: var(--bg);
		position: sticky;
		top: 0;
		z-index: 20;
	}

	.menu-btn {
		display: none;
		width: 32px;
		height: 32px;
		border-radius: 8px;
		border: 1px solid var(--border);
		background: transparent;
		color: var(--fg-muted);
		cursor: pointer;
		align-items: center;
		justify-content: center;
	}

	.left {
		display: flex;
		align-items: center;
		gap: 12px;
		font-size: 0.82rem;
	}
	.conn-pill {
		display: inline-flex;
		align-items: center;
		gap: 6px;
		padding: 3px 9px;
		border-radius: 999px;
		background: var(--err-soft);
		color: var(--err);
		font-family: var(--font-mono);
		font-size: 0.7rem;
	}
	.conn-pill[data-ok='true'] {
		background: var(--ok-soft);
		color: var(--ok);
	}
	.conn-dot {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: currentColor;
	}
	.divider {
		width: 1px;
		height: 14px;
		background: var(--border);
	}
	.session-label {
		font-size: 0.78rem;
		color: var(--fg-subtle);
	}
	.session-id {
		font-family: var(--font-mono);
		font-size: 0.82rem;
		color: var(--fg);
	}

	.right {
		margin-left: auto;
	}
	.mem-btn {
		display: inline-flex;
		align-items: center;
		gap: 8px;
		height: 32px;
		padding: 0 10px;
		border-radius: 8px;
		background: transparent;
		color: var(--fg);
		border: 1px solid var(--border);
		cursor: pointer;
		font-size: 0.85rem;
		transition:
			border-color 0.16s cubic-bezier(0.22, 1, 0.36, 1),
			background 0.16s cubic-bezier(0.22, 1, 0.36, 1);
	}
	.mem-btn:hover {
		background: var(--surface-2);
		border-color: var(--border-strong);
	}
	.mem-btn kbd {
		font-family: var(--font-mono);
		font-size: 0.68rem;
		color: var(--fg-subtle);
		padding: 1px 5px;
		border-radius: 4px;
		background: var(--surface-3);
		border: 1px solid var(--border);
	}

	.feed-wrap {
		flex: 1;
		overflow-y: auto;
		min-height: 0;
	}
	.feed {
		padding: 24px 20px 32px;
		max-width: 920px;
		width: 100%;
		margin: 0 auto;
		display: flex;
		flex-direction: column;
		min-height: 100%;
	}

	.welcome {
		margin: auto 0;
		text-align: left;
		padding: 32px 0 32px 44px;
	}
	.welcome-mark {
		display: inline-flex;
		gap: 6px;
		align-items: flex-end;
		margin-bottom: 24px;
	}
	.welcome-mark .claw {
		width: 4px;
		background: var(--accent);
		border-radius: 2px;
	}
	.welcome-mark .claw:nth-child(1) {
		height: 24px;
		transform: rotate(-18deg) translateY(2px);
	}
	.welcome-mark .claw:nth-child(2) {
		height: 34px;
	}
	.welcome-mark .claw:nth-child(3) {
		height: 24px;
		transform: rotate(18deg) translateY(2px);
	}

	.welcome h1 {
		margin: 0 0 8px;
		font-size: clamp(1.5rem, 2.4vw, 1.875rem);
		font-weight: 500;
		letter-spacing: -0.01em;
		line-height: 1.2;
	}
	.welcome p {
		margin: 0 0 24px;
		color: var(--fg-muted);
		max-width: 58ch;
		line-height: 1.6;
	}

	.suggestions {
		display: grid;
		grid-template-columns: 1fr;
		gap: 8px;
		max-width: 560px;
		margin-top: 24px;
	}
	.suggestion {
		display: flex;
		align-items: center;
		justify-content: space-between;
		gap: 12px;
		padding: 12px 14px;
		border-radius: 10px;
		border: 1px solid var(--border);
		background: var(--surface);
		color: var(--fg-muted);
		font: inherit;
		font-size: 0.9rem;
		text-align: left;
		transition:
			border-color 0.16s cubic-bezier(0.22, 1, 0.36, 1),
			color 0.16s cubic-bezier(0.22, 1, 0.36, 1);
		cursor: pointer;
	}
	.suggestion svg {
		flex-shrink: 0;
		color: var(--fg-faint);
	}
	.suggestion:hover {
		border-color: var(--border-strong);
		color: var(--fg);
	}

	@media (max-width: 820px) {
		.app {
			grid-template-columns: 1fr;
		}
		.app :global(.sidebar) {
			position: fixed;
			top: 0;
			bottom: 0;
			left: 0;
			z-index: 30;
			transform: translateX(-100%);
			transition: transform 0.22s cubic-bezier(0.22, 1, 0.36, 1);
		}
		.app[data-sidebar-open='true'] :global(.sidebar) {
			transform: translateX(0);
			box-shadow: 20px 0 40px -20px rgba(0, 0, 0, 0.6);
		}
		.menu-btn {
			display: inline-flex;
		}
		.mem-btn kbd {
			display: none;
		}
	}
</style>
