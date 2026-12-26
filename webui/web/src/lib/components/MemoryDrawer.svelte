<script lang="ts">
	import { fly, fade } from 'svelte/transition';

	// One curve for the whole app, cubic-bezier(0.22, 1, 0.36, 1), solved for y
	// at x = t so the drawer moves on the same timing as the CSS transitions.
	function appEase(t: number): number {
		const x1 = 0.22;
		const x2 = 0.36;
		const bx = (u: number) => 3 * (1 - u) ** 2 * u * x1 + 3 * (1 - u) * u ** 2 * x2 + u ** 3;
		let lo = 0;
		let hi = 1;
		let u = t;
		for (let i = 0; i < 8; i++) {
			u = (lo + hi) / 2;
			if (bx(u) < t) lo = u;
			else hi = u;
		}
		return 1 - (1 - u) ** 3;
	}

	// Mirrors bridge.MemoryResult from the Go side, which /api/memory always
	// returns as a JSON array.
	type MemoryHit = {
		id: string;
		text: string;
		score: number;
		date: number;
	};

	type Props = {
		open: boolean;
		onClose: () => void;
	};
	let { open, onClose }: Props = $props();

	let q = $state('');
	let results: MemoryHit[] = $state([]);
	let loading = $state(false);
	let error: string | null = $state(null);
	let searched = $state(false);

	let searchTimer: ReturnType<typeof setTimeout> | null = null;

	function scheduleSearch() {
		if (searchTimer) clearTimeout(searchTimer);
		searchTimer = setTimeout(runSearch, 220);
	}

	async function runSearch() {
		const query = q.trim();
		if (!query) {
			results = [];
			error = null;
			searched = false;
			return;
		}
		loading = true;
		error = null;
		try {
			const res = await fetch(`/api/memory?q=${encodeURIComponent(query)}`);
			if (!res.ok) {
				throw new Error(`HTTP ${res.status}`);
			}
			results = (await res.json()) as MemoryHit[];
		} catch (e) {
			error = e instanceof Error ? e.message : String(e);
			results = [];
		} finally {
			loading = false;
			searched = true;
		}
	}

	function onKeydown(ev: KeyboardEvent) {
		if (ev.key === 'Escape') onClose();
	}
</script>

<svelte:window onkeydown={onKeydown} />

{#if open}
	<button
		class="backdrop"
		onclick={onClose}
		aria-label="Close memory drawer"
		transition:fade={{ duration: 160 }}
	></button>
	<section
		class="drawer"
		aria-label="Memory search"
		transition:fly={{ x: 420, duration: 220, easing: appEase }}
	>
		<header>
			<div class="title-row">
				<span class="eyebrow">Oracle AI Database</span>
				<h2>Memory</h2>
			</div>
			<button class="close" onclick={onClose} aria-label="Close">
				<svg
					viewBox="0 0 16 16"
					width="14"
					height="14"
					fill="none"
					stroke="currentColor"
					stroke-width="1.6"
					aria-hidden="true"
				>
					<path d="M4 4l8 8M12 4l-8 8" stroke-linecap="round" />
				</svg>
			</button>
		</header>

		<div class="search">
			<svg
				class="search-icon"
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
			<input
				type="search"
				placeholder="Semantic search…"
				bind:value={q}
				oninput={scheduleSearch}
				autocomplete="off"
				aria-label="Search memory"
			/>
			{#if loading}
				<span class="live-dot" aria-hidden="true"></span>
			{/if}
		</div>

		<div class="body">
			{#if loading && !searched}
				<div class="skeleton-list">
					<div class="skel"></div>
					<div class="skel"></div>
					<div class="skel short"></div>
				</div>
			{:else if error}
				<div class="status err">
					<span>Couldn't reach memory:</span>
					<code>{error}</code>
				</div>
			{:else if searched && results.length === 0}
				<div class="status">
					<span class="empty-icon" aria-hidden="true"></span>
					<span>No hits for</span>
					<code>"{q}"</code>
				</div>
			{:else if !searched && !q.trim()}
				<div class="status idle">
					<span>Search embeddings, scores, and raw traces.</span>
				</div>
			{:else}
				<ul>
					{#each results as h, i (h.id ?? i)}
						<li>
							<div class="hit-head">
								<span class="hit-id">#{h.id ?? i}</span>
								<span class="score">{h.score.toFixed(3)}</span>
							</div>
							<div class="text">{h.text}</div>
							{#if h.date}
								<time class="hit-date">{new Date(h.date * 1000).toLocaleDateString()}</time>
							{/if}
						</li>
					{/each}
				</ul>
			{/if}
		</div>

		<footer class="foot">
			<span class="foot-label">results</span>
			<span class="foot-count">{results.length}</span>
		</footer>
	</section>
{/if}

<style>
	.backdrop {
		position: fixed;
		inset: 0;
		background: rgba(5, 5, 6, 0.6);
		z-index: 40;
		border: 0;
		cursor: default;
	}

	.drawer {
		position: fixed;
		top: 0;
		right: 0;
		bottom: 0;
		width: min(440px, 100%);
		background: var(--surface);
		border-left: 1px solid var(--border);
		z-index: 41;
		display: flex;
		flex-direction: column;
		box-shadow: -24px 0 48px -32px rgba(0, 0, 0, 0.8);
	}

	header {
		display: flex;
		align-items: flex-start;
		justify-content: space-between;
		padding: 20px 20px 16px;
		border-bottom: 1px solid var(--border);
	}
	.title-row {
		display: flex;
		flex-direction: column;
		gap: 2px;
	}
	.eyebrow {
		font-family: var(--font-mono);
		font-size: 0.7rem;
		color: var(--fg-subtle);
	}
	h2 {
		margin: 2px 0 0;
		font-size: 1.15rem;
		font-weight: 500;
		letter-spacing: 0;
	}
	.close {
		display: inline-flex;
		align-items: center;
		justify-content: center;
		width: 30px;
		height: 30px;
		border-radius: 8px;
		background: transparent;
		color: var(--fg-muted);
		border: 1px solid var(--border);
		cursor: pointer;
		transition: background 0.15s ease, border-color 0.15s ease;
	}
	.close:hover {
		background: var(--surface-2);
		border-color: var(--border-strong);
		color: var(--fg);
	}

	.search {
		position: relative;
		margin: 16px 20px;
	}
	.search-icon {
		position: absolute;
		left: 12px;
		top: 50%;
		transform: translateY(-50%);
		color: var(--fg-faint);
	}
	input {
		width: 100%;
		padding: 9px 34px 9px 32px;
		border-radius: 10px;
		border: 1px solid var(--border);
		background: var(--surface);
		color: var(--fg);
		font: inherit;
		font-size: 0.88rem;
		transition: border-color 0.15s ease;
	}
	input::placeholder {
		color: var(--fg-faint);
	}
	input::-webkit-search-cancel-button {
		display: none;
	}
	input:focus {
		outline: none;
		border-color: var(--border-strong);
		box-shadow: 0 0 0 3px rgba(255, 255, 255, 0.05);
	}
	.live-dot {
		position: absolute;
		right: 12px;
		top: 50%;
		transform: translateY(-50%);
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: var(--accent);
	}

	.body {
		margin: 0 20px;
		overflow-y: auto;
		flex: 1;
		padding-bottom: 12px;
	}

	.status {
		display: flex;
		flex-wrap: wrap;
		align-items: center;
		gap: 6px;
		padding: 14px 12px;
		font-size: 0.85rem;
		color: var(--fg-subtle);
		border-radius: 8px;
		background: var(--surface-2);
		border: 1px solid var(--border);
	}
	.status.err {
		background: var(--err-soft);
		color: var(--err);
		border: 0;
	}
	.status code {
		font-family: var(--font-mono);
		font-size: 0.78rem;
		background: rgba(255, 255, 255, 0.04);
		padding: 1px 6px;
		border-radius: 4px;
		color: var(--fg-muted);
	}
	.empty-icon {
		width: 6px;
		height: 6px;
		border-radius: 50%;
		background: var(--fg-faint);
	}

	.skeleton-list {
		display: flex;
		flex-direction: column;
		gap: 8px;
		padding: 4px 0;
	}
	.skel {
		height: 56px;
		border-radius: 8px;
		background: var(--surface-2);
		border: 1px solid var(--border);
	}
	.skel.short {
		width: 70%;
	}

	ul {
		list-style: none;
		margin: 0;
		padding: 0;
		display: flex;
		flex-direction: column;
		gap: 8px;
	}

	li {
		padding: 12px;
		border-radius: 10px;
		background: var(--surface-2);
		border: 1px solid var(--border);
		transition:
			border-color 0.16s cubic-bezier(0.22, 1, 0.36, 1),
			background 0.16s cubic-bezier(0.22, 1, 0.36, 1);
	}
	li:hover {
		border-color: var(--border-strong);
	}

	.hit-head {
		display: flex;
		align-items: center;
		justify-content: space-between;
		margin-bottom: 6px;
	}
	.hit-id {
		font-family: var(--font-mono);
		font-size: 0.7rem;
		color: var(--fg-faint);
	}
	.score {
		font-family: var(--font-mono);
		font-size: 0.72rem;
		color: var(--fg);
		font-variant-numeric: tabular-nums;
	}

	.text {
		white-space: pre-wrap;
		word-break: break-word;
		font-size: 0.88rem;
		line-height: 1.55;
		color: var(--fg);
	}

	.hit-date {
		display: block;
		margin-top: 6px;
		font-family: var(--font-mono);
		font-size: 0.68rem;
		color: var(--fg-faint);
	}

	.foot {
		display: flex;
		align-items: center;
		gap: 10px;
		padding: 12px 20px;
		border-top: 1px solid var(--border);
		font-size: 0.78rem;
		color: var(--fg-subtle);
	}
	.foot-count {
		margin-left: auto;
		color: var(--fg);
	}
</style>
