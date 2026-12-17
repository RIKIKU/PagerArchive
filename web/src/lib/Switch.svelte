<script lang="ts">
	// An on/off switch (R93a), drawn as the integrations' is. Its name says
	// what it's for, and role="switch" its state; the word beside it says the
	// state on the screen.
	let { on, name, off = 'Off', disabled = false, onclick }: { on: boolean; name: string; off?: string; disabled?: boolean; onclick: () => void } = $props();
</script>

<button class="switch" type="button" role="switch" aria-checked={on} aria-label={name} {disabled} {onclick}
	><span class="knob" aria-hidden="true"></span><span aria-hidden="true">{on ? 'On' : off}</span></button
>

<style>
	.switch {
		flex: none;
		justify-content: flex-start;
		min-width: var(--label-min);
		gap: var(--space-sm);
		padding: 0;
		border: 0;
		background: transparent;
		color: var(--fg);
	}
	.switch:hover,
	.switch:active {
		background: transparent;
	}
	.knob {
		position: relative;
		flex: none;
		width: var(--switch-width);
		height: var(--switch-height);
		border-radius: var(--radius-pill);
		background: var(--control-border);
	}
	.knob::after {
		content: '';
		position: absolute;
		top: var(--switch-inset);
		left: var(--switch-inset);
		width: calc(var(--switch-height) - 2 * var(--switch-inset));
		height: calc(var(--switch-height) - 2 * var(--switch-inset));
		border-radius: var(--radius-round);
		background: var(--surface-2);
	}
	.switch[aria-checked='true'] .knob {
		background: var(--accent);
	}
	.switch[aria-checked='true'] .knob::after {
		transform: translateX(calc(var(--switch-width) - var(--switch-height)));
	}
</style>
