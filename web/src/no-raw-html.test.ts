import { readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { describe, expect, it } from 'vitest';

// Agent output (message text, tool arguments, tool results) is untrusted. It is rendered as
// text nodes, so nothing under src/ may use an HTML sink.
const SINKS = [/\{@html\b/, /\binnerHTML\b/, /\bouterHTML\b/, /\binsertAdjacentHTML\b/, /\bdocument\.write\b/];

function sources(dir: string): string[] {
	return readdirSync(dir).flatMap((name) => {
		const path = join(dir, name);
		if (statSync(path).isDirectory()) return sources(path);
		const isSource = /\.(svelte|ts|js)$/.test(name) && !/\.(test|spec)\.(ts|js)$/.test(name);
		return isSource ? [path] : [];
	});
}

describe('frontend HTML sinks', () => {
	const files = sources(import.meta.dirname);

	it('scans the real source tree', () => {
		expect(files.some((f) => f.endsWith('+page.svelte'))).toBe(true);
		expect(files.some((f) => f.endsWith('ToolCallCard.svelte'))).toBe(true);
	});

	it('keeps agent output out of innerHTML and {@html}', () => {
		const offenders = files.flatMap((file) => {
			const text = readFileSync(file, 'utf8');
			return SINKS.filter((sink) => sink.test(text)).map((sink) => `${file}: ${sink}`);
		});
		expect(offenders).toEqual([]);
	});
});
