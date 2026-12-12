<script lang="ts" module>
	/** A locality on the heat layer (R38c): where, and its jobs. */
	export interface HeatPoint {
		name: string;
		lon: number;
		lat: number;
		jobs: number;
	}
</script>

<script lang="ts">
	// R35: located messages on a self-hosted map. Tiles come from the API's
	// PMTiles extract with range requests; fonts and icons are bundled. No
	// third party is contacted (ADR 0001). MapLibre is loaded only here.
	import 'maplibre-gl/dist/maplibre-gl.css';
	import * as maplibregl from 'maplibre-gl';
	import type { FeatureCollection, Point } from 'geojson';
	import workerUrl from 'maplibre-gl/dist/maplibre-gl-worker.mjs?worker&url';
	import { Protocol } from 'pmtiles';
	import { layers, namedFlavor } from '@protomaps/basemaps';
	import { onMount } from 'svelte';
	import { pushState } from '$app/navigation';
	import { page } from '$app/state';
	import type { Message, Meta } from './api.ts';
	import Icon from './Icon.svelte';
	import { icons } from './icons.ts';
	import { screen } from './screen.svelte.ts';
	import { areaOutlines, areaShown, showArea, showStations, stationPoints, stationsShown } from './areaLayers.svelte.ts';

	// variant 'single': the small map in a message's detail view (R35c), one
	// point and no clusters, below the text on phones (P2). variant 'heat':
	// the busiest localities' report (R38c), a heat layer of localities
	// weighted by their jobs, each labelled with its number, instead of
	// messages.
	let {
		messages = [],
		meta,
		focus = null,
		variant = 'full',
		heat = [],
		strip = '',
		onselect = () => {}
	}: {
		messages?: Message[];
		meta: Meta;
		focus?: number | null;
		variant?: 'full' | 'single' | 'heat';
		heat?: HeatPoint[];
		// R35f: what the map is for, in a strip above it in full screen.
		strip?: string;
		onselect?: (ids: number[]) => void;
	} = $props();
	const single = $derived(variant === 'single');

	let container: HTMLDivElement;
	let map: maplibregl.Map | undefined;
	let ready = $state(false);
	// Without WebGL (turned off, or some headless browsers) there is no map;
	// the page still lists the located messages.
	let unavailable = $state(false);
	let fitted = false;

	// R35f: full screen. Where the browser can put an element full screen
	// (and not on a phone), the map and its strip are (the Fullscreen API);
	// otherwise, and on phones, they're a fixed overlay over the whole
	// viewport, moved to the end of the body so nothing on the page (a
	// stacking context, a container) holds it in, with a history entry of
	// its own so Back closes it. The map keeps its centre and zoom both ways.
	const uid = $props.id();
	let slot: HTMLDivElement;
	let frame: HTMLDivElement;
	let button: HTMLButtonElement | undefined = $state();
	let open = $state(false);
	let overlay = $state(false);
	let tipOff = $state(false);
	let inerted: Element[] = [];
	// Where the page was scrolled to, to come back to it.
	let scrolled = [0, 0];

	/** The map fills its new size: a frame after the change. */
	function resized() {
		requestAnimationFrame(() => map?.resize());
	}

	async function enter() {
		if (open) return;
		scrolled = [scrollX, scrollY];
		if (!screen.phone && document.fullscreenEnabled && typeof frame.requestFullscreen === 'function') {
			try {
				await frame.requestFullscreen();
				return;
			} catch {
				// Refused: the overlay instead.
			}
		}
		pushState('', { ...page.state, mapFullscreen: uid });
		showOverlay();
	}

	function showOverlay() {
		overlay = true;
		open = true;
		document.body.append(frame);
		// The page behind can't be reached (focus, screen readers) or scrolled.
		for (const el of document.body.children) {
			if (el !== frame && !el.hasAttribute('inert')) {
				el.setAttribute('inert', '');
				inerted.push(el);
			}
		}
		button?.focus({ preventScroll: true });
		resized();
	}

	function hideOverlay(refocus = true) {
		if (!overlay) return;
		overlay = false;
		open = false;
		for (const el of inerted) el.removeAttribute('inert');
		inerted = [];
		slot?.append(frame);
		if (refocus) button?.focus({ preventScroll: true });
		resized();
	}

	function exit() {
		if (document.fullscreenElement === frame) document.exitFullscreen();
		else if (overlay) {
			// Its history entry goes too, so Back then leaves the page as before.
			history.back();
		}
	}

	// The page behind doesn't scroll, or keep its scroll bar's room (app.css);
	// closed, it's where it was (the wider page may have scrolled less).
	$effect(() => {
		if (!open) return;
		document.documentElement.classList.add('map-full');
		return () => {
			document.documentElement.classList.remove('map-full');
			scrollTo(scrolled[0], scrolled[1]);
		};
	});

	// Back (the button or a phone's back gesture) closes the overlay: it
	// leaves the overlay's own history entry, a shallow one (SvelteKit's
	// pushState), so the page itself stays.
	$effect(() => {
		if (!overlay) return;
		const back = () => hideOverlay();
		addEventListener('popstate', back);
		return () => removeEventListener('popstate', back);
	});

	function frameKey(e: KeyboardEvent) {
		if (e.key !== 'Escape') return;
		tipOff = true;
		if (overlay) exit();
	}

	// The map's credits (R5, R35g): the address data's here; the background
	// map's and each shown layer of areas' come with their sources, so a
	// hidden layer's credit goes with it (R88c).
	function credits(): string[] | undefined {
		const out = meta.attribution ? [`Address data: ${meta.attribution}`] : [];
		// R35j: the stations' credit, on the maps that show messages.
		if (variant !== 'heat' && meta.stations?.attribution) out.push(`Stations: ${meta.stations.attribution}`);
		return out.length ? out : undefined;
	}

	// R35g: the credits are MapLibre's compact attribution (it gathers each
	// shown source's credit), its ⓘ a real button here, "Map credits" (an
	// icon button like the map's others, tokens only), that opens and closes
	// the credit line beside it. They're open when the map opens and close
	// when the viewer moves, zooms or clicks the map, or after five seconds,
	// as the OpenStreetMap Foundation's attribution guidelines allow for an
	// interactive map; not while the pointer or focus is on them, and not
	// once the viewer has opened or closed them. Phones too: the guidelines
	// make no exception for small screens, so they don't start closed there.
	const creditsFor = 5_000;
	let creditsTimer: ReturnType<typeof setTimeout> | undefined;
	let creditsBox: HTMLDivElement | undefined;
	class Credits extends maplibregl.AttributionControl {
		onAdd(m: maplibregl.Map): HTMLElement {
			const details = super.onAdd(m);
			// The same control, as a box and a button instead of MapLibre's
			// details and summary (which aren't a button to assistive technology).
			const box = document.createElement('div');
			box.className = `${details.className} credits`;
			const line = this._innerContainer;
			line.id = `${uid}-credits`;
			const button = document.createElement('button');
			button.type = 'button';
			button.className = 'secondary icon-button credits-button';
			button.setAttribute('aria-label', 'Map credits');
			button.setAttribute('aria-controls', line.id);
			button.innerHTML = `<svg class="ui-icon" viewBox="0 0 24 24" aria-hidden="true" focusable="false">${icons.help}</svg>`;
			button.addEventListener('click', () => {
				// The viewer's own choice, which no timer undoes.
				clearTimeout(creditsTimer);
				showCredits(!box.classList.contains('maplibregl-compact-show'));
			});
			box.append(line, button);
			details.remove();
			this._container = box;
			this._compactButton = button;
			creditsBox = box;
			// Its state, whoever changes it (MapLibre closes it on a drag too).
			const sync = () => button.setAttribute('aria-expanded', String(box.classList.contains('maplibregl-compact-show')));
			new MutationObserver(sync).observe(box, { attributes: true, attributeFilter: ['class'] });
			sync();
			return box;
		}
	}
	function showCredits(shown: boolean) {
		creditsBox?.classList.toggle('maplibregl-compact-show', shown);
	}
	function collapseCredits() {
		clearTimeout(creditsTimer);
		showCredits(false);
	}
	function collapseCreditsLater(after = creditsFor) {
		clearTimeout(creditsTimer);
		creditsTimer = setTimeout(() => {
			if (creditsBox?.matches(':hover, :focus-within')) collapseCreditsLater(1_000);
			else collapseCredits();
		}, after);
	}

	maplibregl.setWorkerUrl(workerUrl);
	let protocolAdded = false;

	// A colour token as the browser draws it: tokens are written once for
	// both themes, light-dark(…), which only an element's computed colour
	// resolves (app.css).
	function token(name: string): string {
		const probe = document.createElement('span');
		probe.style.color = `var(${name})`;
		probe.hidden = true;
		document.documentElement.append(probe);
		const colour = getComputedStyle(probe).color;
		probe.remove();
		return colour;
	}

	// A type-scale token in pixels, for text drawn by the map.
	function rem(name: string): number {
		return parseFloat(getComputedStyle(document.documentElement).getPropertyValue(name)) * parseFloat(getComputedStyle(document.documentElement).fontSize);
	}

	// A size token in pixels (px, or rem times the root's font size).
	function px(name: string): number {
		const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
		return v.endsWith('rem') ? rem(name) : parseFloat(v);
	}

	// A plain number token, such as an opacity.
	function number(name: string): number {
		return parseFloat(getComputedStyle(document.documentElement).getPropertyValue(name));
	}

	// A font token, its quotes removed: the name of one of the map's own
	// fonts (static/map/fonts).
	function font(name: string): string {
		return getComputedStyle(document.documentElement).getPropertyValue(name).trim().replace(/^['"]|['"]$/g, '');
	}

	// Clusters grow at these numbers of messages (data, not look).
	const clusterSteps = [10, 50];

	// What the messages are drawn with, from the tokens (R82c), kept on the
	// map's element so a test can see the map follows them.
	let drawn = $state('');
	// Where the map is looking (centre and zoom), kept on its element too, so
	// a test can see full screen keeps it (R35f).
	let view = $state('');
	function looked() {
		if (!map) return;
		const c = map.getCenter();
		view = `${c.lng.toFixed(6)},${c.lat.toFixed(6)},${map.getZoom().toFixed(2)}`;
	}

	function dark(): boolean {
		const t = document.documentElement.dataset.theme;
		return t ? t === 'dark' : matchMedia('(prefers-color-scheme: dark)').matches;
	}

	function style(): maplibregl.StyleSpecification {
		const origin = location.origin;
		const flavor = dark() ? 'dark' : 'light';
		const base: maplibregl.StyleSpecification = {
			version: 8,
			glyphs: `${origin}/map/fonts/{fontstack}/{range}.pbf`,
			sprite: `${origin}/map/sprites/v4/${flavor}`,
			sources: {},
			layers: [{ id: 'background', type: 'background', paint: { 'background-color': token('--surface') } }]
		};
		if (meta.map_tiles) {
			base.sources.protomaps = {
				type: 'vector',
				url: `pmtiles://${origin}/api/v1/map/tiles.pmtiles`,
				// Without an override, the credit comes from the extract's metadata.
				...(meta.map_attribution ? { attribution: meta.map_attribution } : {})
			};
			base.layers = layers('protomaps', namedFlavor(flavor), { lang: 'en' }) as maplibregl.LayerSpecification[];
		}
		return base;
	}

	type Props = { id: number; priority: string; approximate: boolean; station: boolean };

	/** Where a message is drawn: where it's placed, or else (R35j) at the
	 * station its alias names, which only the map page's messages have. */
	function placeOf(m: Message): [number, number] | undefined {
		if (m.location) return [m.location.lon, m.location.lat];
		if (m.station && !single) return [m.station.lon, m.station.lat];
		return undefined;
	}

	function geojson(): FeatureCollection<Point, Props> {
		return {
			type: 'FeatureCollection',
			features: messages
				.filter((m) => placeOf(m))
				.map((m) => ({
					type: 'Feature',
					id: m.id,
					geometry: { type: 'Point', coordinates: placeOf(m)! },
					properties: { id: m.id, priority: m.priority ?? 'none', approximate: m.location?.approximate ?? false, station: !m.location }
				}))
		};
	}
	// The pages drawn at a station (R35j), and where the first is in the
	// map's pixels, kept on the map's element for a test.
	let atStations = $state(0);
	let stationAt = $state('');
	function stationsAt() {
		if (!map?.getLayer('station-rings')) return;
		const rings = map.queryRenderedFeatures({ layers: ['station-rings'] });
		atStations = new Set(rings.map((f) => f.properties.id)).size;
		const p = rings[0] ? map.project((rings[0].geometry as Point).coordinates as [number, number]) : undefined;
		stationAt = p ? `${Math.round(p.x)},${Math.round(p.y)}` : '';
	}

	function heatGeojson(): FeatureCollection<Point, { name: string; jobs: number; label: string }> {
		return {
			type: 'FeatureCollection',
			features: heat.map((h) => ({
				type: 'Feature',
				geometry: { type: 'Point', coordinates: [h.lon, h.lat] },
				properties: { name: h.name, jobs: h.jobs, label: `${h.name}: ${h.jobs}` }
			}))
		};
	}

	// R38c: the heat layer, its colours and radius from the tokens, and a
	// label with each locality's name and jobs, so colour isn't the only cue.
	function addHeatLayers() {
		if (!map) return;
		const most = Math.max(1, ...heat.map((h) => h.jobs));
		const look = { radius: px('--map-heat-radius'), font: font('--map-font'), label: rem('--text-sm'), halo: px('--map-stroke') };
		drawn = JSON.stringify(look);
		// From none at no density to the accent at the most (data, then tokens).
		const ramp = ['interpolate', ['linear'], ['heatmap-density'], 0, token('--map-heat-none'), 0.2, token('--map-heat-low'), 1, token('--map-heat-high')];
		map.addSource('heat', { type: 'geojson', data: heatGeojson() });
		map.addLayer({
			id: 'heat',
			type: 'heatmap',
			source: 'heat',
			paint: {
				'heatmap-weight': ['/', ['get', 'jobs'], most],
				'heatmap-radius': look.radius,
				'heatmap-color': ramp as maplibregl.ExpressionSpecification,
				'heatmap-opacity': 0.85
			}
		});
		map.addLayer({
			id: 'heat-labels',
			type: 'symbol',
			source: 'heat',
			layout: { 'text-field': ['get', 'label'], 'text-font': [look.font], 'text-size': look.label, 'text-allow-overlap': false },
			paint: { 'text-color': token('--fg'), 'text-halo-color': token('--bg'), 'text-halo-width': look.halo }
		});
	}

	// R88c: the network's layers of areas, on every map, each outlined and
	// labelled in its own style (tokens) under what the map shows (the
	// messages, the page's marker, the heat), the later over the earlier,
	// each shown or hidden by its own checkbox in the map's layers panel:
	// one choice for every map in this browser (areaLayers.svelte.ts). The
	// outlines are asked for by their version, once for every map the page
	// opens, and the browser keeps them until the areas change.
	const areaLayers = $derived(meta.areas ?? []);
	// How many outlines of each layer are drawn, kept on its checkbox for a test.
	let areasDrawn: Record<string, number> = $state({});
	// The names each layer's labels show, kept on its checkbox for a test.
	let areasLabelled: Record<string, string> = $state({});

	// A dash token as MapLibre's line-dasharray (in multiples of the line's
	// width), or undefined for a solid line.
	function dashes(name: string): number[] | undefined {
		const v = getComputedStyle(document.documentElement).getPropertyValue(name).trim();
		return v && v !== 'none' ? v.split(/\s+/).map(Number) : undefined;
	}

	function addAreaLayers() {
		if (!map) return;
		for (const l of areaLayers) {
			const o = l.outline;
			const look = {
				line: token(`--map-area-${o}-line`),
				width: px(`--map-area-${o}-stroke`),
				dash: dashes(`--map-area-${o}-dash`),
				// R35j: faint, so the pages stay the focus.
				opacity: number('--map-area-opacity'),
				label: token(`--map-area-${o}-label`),
				font: font('--map-font'),
				size: rem('--text-sm'),
				halo: px('--map-stroke')
			};
			const visibility = areaShown(l.id) ? 'visible' : 'none';
			const source = `areas-${l.id}`;
			// Its credit is the source's: MapLibre credits only the sources of shown layers.
			map.addSource(source, {
				type: 'geojson',
				data: { type: 'FeatureCollection', features: [] },
				attribution: `${l.label} outlines: ${l.attribution}`
			});
			const drawnOn = map;
			areaOutlines(l.id, l.version)
				.then((data) => (drawnOn.getSource(source) as maplibregl.GeoJSONSource | undefined)?.setData(data))
				.catch(() => {
					// Not drawn: the map works without them.
				});
			// Outlines are the features without a label point's mark.
			map.addLayer({
				id: `area-lines-${l.id}`,
				type: 'line',
				source,
				filter: ['!', ['has', 'label']],
				layout: { visibility, 'line-join': 'round', 'line-cap': o === 'dotted' ? 'round' : 'butt' },
				paint: { 'line-color': look.line, 'line-width': look.width, 'line-opacity': look.opacity, ...(look.dash ? { 'line-dasharray': look.dash } : {}) }
			});
			map.addLayer({
				id: `area-labels-${l.id}`,
				type: 'symbol',
				source,
				filter: ['has', 'label'],
				layout: {
					visibility,
					'text-field': ['concat', `${l.label} `, ['get', 'name']],
					'text-font': [look.font],
					'text-size': look.size,
					'text-allow-overlap': false
				},
				paint: { 'text-color': look.label, 'text-halo-color': token('--map-area-halo'), 'text-halo-width': look.halo }
			});
		}
	}

	// R35k: the Stations layer, every station in the network profile's
	// stations file, on the maps that show messages (not the heat map), over
	// the areas and under the messages, so a page at its station (R35j) is a
	// ring round the square. Shown or hidden from the layers panel, one
	// choice for every map in this browser, as an areas layer is. Not
	// clustered, and not selectable: a station isn't a page.
	const stationsOn = $derived(variant !== 'heat' && !!meta.stations?.version);
	// The image's colour, how many squares are drawn and of which stations
	// (one each), and which labels, kept on the layer's checkbox for a test.
	let stationsFill = $state('');
	let stationsDrawn = $state(0);
	let stationsLabelled = $state('');
	let stationsNamed = $state('');
	// The labels from this zoom (data, not look): the names would crowd a
	// whole network's map.
	const stationLabelZoom = 12;

	// The square, drawn now from the tokens at the screen's pixel density: a
	// symbol layer's icon (a circle layer draws only circles), drawn again
	// whenever the layers are (a theme or look change restyles the map).
	function stationImage(m: maplibregl.Map, look: { fill: string; outline: string; size: number; stroke: number }) {
		const ratio = Math.max(1, Math.round(devicePixelRatio || 1));
		const side = Math.round((look.size + 2 * look.stroke) * ratio);
		const inset = Math.round(look.stroke * ratio);
		const canvas = document.createElement('canvas');
		canvas.width = canvas.height = side;
		const ctx = canvas.getContext('2d');
		if (!ctx) return false;
		ctx.fillStyle = look.outline;
		ctx.fillRect(0, 0, side, side);
		ctx.fillStyle = look.fill;
		ctx.fillRect(inset, inset, side - 2 * inset, side - 2 * inset);
		if (m.hasImage('station-square')) m.removeImage('station-square');
		m.addImage('station-square', ctx.getImageData(0, 0, side, side), { pixelRatio: ratio });
		return true;
	}

	function addStationLayers() {
		if (!map || !stationsOn) return;
		const look = {
			fill: token('--map-station-fill'),
			outline: token('--map-station-outline'),
			size: px('--map-station-size'),
			stroke: px('--map-stroke'),
			label: token('--map-station-label'),
			halo: px('--map-stroke'),
			font: font('--map-font'),
			text: rem('--text-sm'),
			gap: px('--space-xs')
		};
		if (!stationImage(map, look)) return;
		stationsFill = look.fill;
		const visibility = stationsShown() ? 'visible' : 'none';
		map.addSource('stations', { type: 'geojson', data: { type: 'FeatureCollection', features: [] } });
		const drawnOn = map;
		stationPoints(meta.stations!.version)
			.then((data) => (drawnOn.getSource('stations') as maplibregl.GeoJSONSource | undefined)?.setData(data))
			.catch(() => {
				// Not drawn: the map works without them.
			});
		map.addLayer({
			id: 'station-squares',
			type: 'symbol',
			source: 'stations',
			layout: { visibility, 'icon-image': 'station-square', 'icon-allow-overlap': true, 'icon-ignore-placement': true },
			paint: {}
		});
		// The name beside the square, as the areas' labels are drawn.
		map.addLayer({
			id: 'station-labels',
			type: 'symbol',
			source: 'stations',
			minzoom: stationLabelZoom,
			layout: {
				visibility,
				'text-field': ['get', 'name'],
				'text-font': [look.font],
				'text-size': look.text,
				'text-anchor': 'left',
				'text-offset': [(look.size / 2 + look.stroke + look.gap) / look.text, 0],
				'text-allow-overlap': false
			},
			paint: { 'text-color': look.label, 'text-halo-color': token('--map-area-halo'), 'text-halo-width': look.halo }
		});
	}

	// R35l: the map page's key, in the layers panel after the layers: what
	// each mark the map draws of the pages means, only those it draws now
	// (each priority's point, a street-only ring, a numbered group, a page at
	// its station). The layers' own switches are the key to the outlines and
	// the stations: each has its sample beside it. Each sample is drawn with
	// the tokens the map draws with.
	type KeyEntry = { id: string; label: string; priority?: string };
	const key: KeyEntry[] = $derived.by(() => {
		if (variant !== 'full') return [];
		const shown = messages.filter((m) => placeOf(m));
		if (!shown.length) return [];
		const out: KeyEntry[] = [];
		const has = (p: string) => shown.some((m) => (m.priority ?? 'none') === p);
		if (has('Emergency')) out.push({ id: 'emergency', label: 'Emergency page', priority: 'Emergency' });
		if (has('Non-emergency')) out.push({ id: 'nonemergency', label: 'Non-emergency page', priority: 'Non-emergency' });
		if (has('Admin')) out.push({ id: 'admin', label: 'Admin page', priority: 'Admin' });
		if (shown.some((m) => !['Emergency', 'Non-emergency', 'Admin'].includes(m.priority ?? 'none'))) out.push({ id: 'other', label: 'Page, no priority' });
		if (shown.some((m) => m.location?.approximate)) out.push({ id: 'approximate', label: 'Street only, no number' });
		if (shown.length > 1) out.push({ id: 'cluster', label: 'Pages close together: select or zoom in' });
		if (shown.some((m) => !m.location)) out.push({ id: 'station', label: 'Page at its station, no address' });
		return out;
	});

	// The choice, made on this map, another one or in another tab, drawn.
	$effect(() => {
		const shown = areaLayers.map((l) => [l.id, areaShown(l.id)] as const);
		const stations = stationsShown();
		if (!ready || !map) return;
		const show = (layer: string, on: boolean) => {
			if (map?.getLayer(layer) && map.getLayoutProperty(layer, 'visibility') !== (on ? 'visible' : 'none')) map.setLayoutProperty(layer, 'visibility', on ? 'visible' : 'none');
		};
		for (const [id, on] of shown) {
			for (const layer of [`area-lines-${id}`, `area-labels-${id}`]) show(layer, on);
		}
		for (const layer of ['station-squares', 'station-labels']) show(layer, stations);
	});

	// The layers control (R88c): one small button in the map's corner that
	// opens a panel with a checkbox for each layer. Closed at first; Escape,
	// a click or focus elsewhere, or the button again closes it. Focus goes
	// to the first checkbox on opening, and back to the button on Escape.
	let layersBox: HTMLDivElement | undefined = $state();
	let layersButton: HTMLButtonElement | undefined = $state();
	let layersPanel: HTMLFieldSetElement | undefined = $state();
	let layersOpen = $state(false);
	let layersTipOff = $state(false);
	function openLayers(next: boolean) {
		layersOpen = next;
		// R35g: opening the panel is the viewer acting on the map: the credits
		// close, so they never cover the panel (or its key, R35l).
		if (next) collapseCredits();
		if (next)
			requestAnimationFrame(() => {
				layersPanel?.querySelector('input')?.focus();
				markerInSight();
			});
	}
	// R88c: on a message's small map the open panel would cover the page's
	// marker, in the middle: the marker moves beside it (or below, if there's
	// no room beside), where it stays.
	function markerInSight() {
		const m = single ? messages.find((x) => x.location) : undefined;
		if (!m || !map || !layersPanel) return;
		const point: [number, number] = [m.location!.lon, m.location!.lat];
		const at = map.project(point);
		const box = container.getBoundingClientRect();
		const panel = layersPanel.getBoundingClientRect();
		const room = px('--map-point-radius') + px('--map-ring-stroke') + px('--space-sm');
		const right = panel.right - box.left + room;
		const bottom = panel.bottom - box.top + room;
		const under = at.x > panel.left - box.left - room && at.x < right && at.y > panel.top - box.top - room && at.y < bottom;
		if (!under) return;
		const padding = { top: 0, right: 0, bottom: 0, left: 0 };
		if (box.width - right >= 2 * room) padding.left = right;
		else if (box.height - bottom >= 2 * room) padding.top = bottom;
		else return;
		map.easeTo({ center: point, padding, duration: 0 });
	}
	function layersOutside(ev: Event) {
		if (layersOpen && layersBox && !layersBox.contains(ev.target as Node)) layersOpen = false;
	}
	function layersKey(ev: KeyboardEvent) {
		if (ev.key !== 'Escape') return;
		if (!layersOpen) {
			layersTipOff = true;
			return;
		}
		// Only the panel closes: not the full-screen overlay too.
		ev.stopPropagation();
		layersOpen = false;
		layersButton?.focus();
	}

	// The areas first: what the map shows is drawn over them, the stations
	// (R35k) next, then the messages.
	function addLayers() {
		addAreaLayers();
		addStationLayers();
		if (variant === 'heat') addHeatLayers();
		else addMessageLayers();
		// The app's own layers, bottom first, kept on the map's element for a test.
		stacked =
			map
				?.getLayersOrder()
				.filter((id) => /^(area-|heat|station-squares$|station-labels$|clusters$|cluster-count$|station-rings$|points$)/.test(id))
				.join(' ') ?? '';
	}
	let stacked = $state('');
	// Where the page's marker is on a message's map, in the map's pixels, for a test.
	let marker = $state('');
	function markerAt() {
		const m = single ? messages.find((x) => x.location) : undefined;
		if (!m || !map) return;
		const at = map.project([m.location!.lon, m.location!.lat]);
		marker = `${Math.round(at.x)},${Math.round(at.y)}`;
	}

	function addMessageLayers() {
		if (!map) return;
		const look = {
			point: px('--map-point-radius'),
			clusters: [px('--map-cluster-radius-small'), px('--map-cluster-radius-medium'), px('--map-cluster-radius-large')],
			distance: px('--map-cluster-distance'),
			stroke: px('--map-stroke'),
			ring: px('--map-ring-stroke'),
			stationDot: px('--map-station-dot'),
			stationRing: px('--map-station-ring'),
			font: font('--map-font'),
			label: rem('--text-sm'),
			colours: [token('--accent'), token('--bg'), token('--emergency-bg'), token('--nonemergency-bg'), token('--admin-bg')]
		};
		drawn = JSON.stringify(look);
		map.addSource('messages', {
			type: 'geojson',
			data: geojson(),
			cluster: !single,
			clusterRadius: look.distance,
			clusterMaxZoom: 15
		});
		const fill = [
			'match',
			['get', 'priority'],
			'Emergency',
			token('--emergency-bg'),
			'Non-emergency',
			token('--nonemergency-bg'),
			'Admin',
			token('--admin-bg'),
			token('--accent')
		] as maplibregl.ExpressionSpecification;
		map.addLayer({
			id: 'clusters',
			type: 'circle',
			source: 'messages',
			filter: ['has', 'point_count'],
			paint: {
				'circle-color': token('--accent'),
				'circle-radius': ['step', ['get', 'point_count'], look.clusters[0], clusterSteps[0], look.clusters[1], clusterSteps[1], look.clusters[2]],
				'circle-stroke-width': look.stroke,
				'circle-stroke-color': token('--bg')
			}
		});
		map.addLayer({
			id: 'cluster-count',
			type: 'symbol',
			source: 'messages',
			filter: ['has', 'point_count'],
			layout: { 'text-field': ['get', 'point_count_abbreviated'], 'text-font': [look.font], 'text-size': look.label },
			paint: { 'text-color': token('--bg') }
		});
		// R35j: a page shown at its alias's station, not at an address: a ring
		// in its priority's colour with a small dot inside (below), so it tells
		// apart from a placed point and from an approximate one's ring.
		map.addLayer({
			id: 'station-rings',
			type: 'circle',
			source: 'messages',
			filter: ['all', ['!', ['has', 'point_count']], ['==', ['get', 'station'], true]],
			paint: {
				'circle-radius': look.stationRing,
				'circle-opacity': 0,
				'circle-stroke-color': fill,
				'circle-stroke-width': look.stroke
			}
		});
		// An approximate location (the street's centroid) is drawn as a ring.
		map.addLayer({
			id: 'points',
			type: 'circle',
			source: 'messages',
			filter: ['!', ['has', 'point_count']],
			paint: {
				'circle-radius': ['case', ['get', 'station'], look.stationDot, look.point],
				'circle-color': ['case', ['get', 'approximate'], token('--bg'), fill],
				'circle-stroke-color': ['case', ['get', 'station'], token('--bg'), fill],
				'circle-stroke-width': ['case', ['get', 'approximate'], look.ring, look.stroke]
			}
		});
	}

	function fit(force = false) {
		if (!map || (fitted && !force)) return;
		if (variant === 'heat') {
			if (!heat.length) return;
			const b = new maplibregl.LngLatBounds();
			for (const h of heat) b.extend([h.lon, h.lat]);
			map.fitBounds(b, { padding: 64, maxZoom: 13, duration: 0 });
			fitted = true;
			return;
		}
		const pts = messages.filter((m) => placeOf(m));
		const target = focus != null ? pts.find((m) => m.id === focus) : undefined;
		if (target) {
			map.jumpTo({ center: placeOf(target)!, zoom: 16 });
			onselect([target.id]);
		} else if (pts.length) {
			const b = new maplibregl.LngLatBounds();
			for (const m of pts) b.extend(placeOf(m)!);
			map.fitBounds(b, { padding: 48, maxZoom: 15, duration: 0 });
		} else return;
		fitted = true;
	}

	onMount(() => {
		if (!protocolAdded) {
			maplibregl.addProtocol('pmtiles', new Protocol().tile);
			protocolAdded = true;
		}
		try {
			map = new maplibregl.Map({
			container,
			style: style(),
			center: [0, 0],
			zoom: 1,
			attributionControl: false,
			cooperativeGestures: false
			});
		} catch {
			unavailable = true;
			return;
		}
		map.addControl(new maplibregl.NavigationControl({ showCompass: false }), 'top-right');
		map.addControl(new Credits({ compact: true, customAttribution: credits() }), 'bottom-right');
		map.on('load', () => {
			addLayers();
			ready = true;
			fit();
			// R35g: the credits close after a while, once the map is drawn.
			map?.once('idle', () => {
				collapseCreditsLater();
			});
		});
		// WebKit sometimes keeps showing a frame from before the points were
		// drawn (seen in about 1 in 20 detail views in the A34 check); one
		// more frame once everything has loaded shows them.
		map.once('idle', () => map?.triggerRepaint());
		map.on('idle', () => {
			markerAt();
			stationsAt();
			// R35k: the squares and the labels drawn, for a test.
			if (map?.getLayer('station-squares')) {
				const off = map.getLayoutProperty('station-squares', 'visibility') === 'none';
				const squares = off ? [] : map.queryRenderedFeatures({ layers: ['station-squares'] });
				stationsDrawn = squares.length;
				stationsNamed = [...new Set(squares.map((f) => String(f.properties.name)))].sort().join('|');
				stationsLabelled = off ? '' : [...new Set(map.queryRenderedFeatures({ layers: ['station-labels'] }).map((f) => String(f.properties.name)))].sort().join('|');
			}
			for (const l of areaLayers) {
				const id = `area-lines-${l.id}`;
				if (map?.getLayer(id)) areasDrawn[l.id] = map.getLayoutProperty(id, 'visibility') === 'none' ? 0 : map.queryRenderedFeatures({ layers: [id] }).length;
				// R35j: the names its labels show, for a test.
				const labels = `area-labels-${l.id}`;
				if (map?.getLayer(labels))
					areasLabelled[l.id] =
						map.getLayoutProperty(labels, 'visibility') === 'none'
							? ''
							: [...new Set(map.queryRenderedFeatures({ layers: [labels] }).map((f) => String(f.properties.name)))].sort().join(' ');
			}
		});
		// R35g: the viewer moving, zooming or clicking the map closes the
		// credits; the map's own moves (fitting the messages) don't.
		map.on('movestart', (e) => {
			if (e.originalEvent) collapseCredits();
		});
		map.on('click', collapseCredits);
		map.on('moveend', looked);
		map.on('resize', looked);
		map.on('click', 'clusters', async (e) => {
			const f = e.features?.[0];
			if (!f || !map) return;
			const src = map.getSource('messages') as maplibregl.GeoJSONSource;
			const zoom = await src.getClusterExpansionZoom(f.properties.cluster_id);
			// Copies sent to several call signs share one point and never separate:
			// list them instead of zooming forever.
			if (zoom > 15) {
				const leaves = await src.getClusterLeaves(f.properties.cluster_id, 100, 0);
				onselect(leaves.map((l) => l.properties!.id as number));
			} else {
				map.easeTo({ center: (f.geometry as Point).coordinates as [number, number], zoom });
			}
		});
		for (const id of ['station-rings', 'points']) map.on('click', id, (e) => onselect([...new Set((e.features ?? []).map((f) => f.properties.id as number))]));
		for (const id of ['clusters', 'station-rings', 'points']) {
			map.on('mouseenter', id, () => (map!.getCanvas().style.cursor = 'pointer'));
			map.on('mouseleave', id, () => (map!.getCanvas().style.cursor = ''));
		}
		// Follow the colour theme and the look (R82d), when one of them has
		// changed: a restyle that changes nothing would only restart the map.
		const drawnIn = () => `${dark()} ${document.documentElement.dataset.look ?? ''}`;
		let styledIn = drawnIn();
		const restyle = () => {
			if (!map || drawnIn() === styledIn) return;
			styledIn = drawnIn();
			map.setStyle(style());
			map.once('style.load', addLayers);
		};
		const mq = matchMedia('(prefers-color-scheme: dark)');
		mq.addEventListener('change', restyle);
		const mo = new MutationObserver(restyle);
		mo.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-look'] });
		// R35f: in and out of the browser's full screen (the button, or Esc).
		const fullscreen = () => {
			if (overlay) return;
			open = document.fullscreenElement === frame;
			resized();
		};
		document.addEventListener('fullscreenchange', fullscreen);
		return () => {
			document.removeEventListener('fullscreenchange', fullscreen);
			if (document.fullscreenElement === frame) document.exitFullscreen().catch(() => {});
			hideOverlay(false);
			frame.remove();
			mq.removeEventListener('change', restyle);
			mo.disconnect();
			clearTimeout(creditsTimer);
			map?.remove();
			map = undefined;
		};
	});

	// New and reloaded messages, or localities.
	$effect(() => {
		const data = variant === 'heat' ? heatGeojson() : geojson();
		if (!ready || !map) return;
		(map.getSource(variant === 'heat' ? 'heat' : 'messages') as maplibregl.GeoJSONSource | undefined)?.setData(data);
		fit();
	});

	/** Re-fits the map, e.g. after the filters change. */
	export function refit() {
		fitted = false;
		fit(true);
	}
</script>

<svelte:window onclick={layersOutside} onfocusin={layersOutside} />

<!-- R35f: the slot keeps the map's room on the page while the overlay is away at the end of the body. -->
<div class="slot" class:away={overlay} class:small={single} bind:this={slot}>
	<!-- svelte-ignore a11y_no_static_element_interactions, a11y_no_noninteractive_element_interactions (Escape closes the overlay and hides the tooltip: WCAG 1.4.13) -->
	<div
		class="frame"
		class:open
		class:overlay
		bind:this={frame}
		role={open ? 'dialog' : undefined}
		aria-modal={open ? 'true' : undefined}
		aria-labelledby={open ? `${uid}-strip` : undefined}
		data-testid="map-frame"
		data-fullscreen={open ? (overlay ? 'overlay' : 'native') : undefined}
		onkeydown={frameKey}
	>
		{#if open}<p class="strip" id="{uid}-strip" data-testid="map-strip">{strip || 'Map'}</p>{/if}
		<div class="stage">
			<div
				class="map"
				class:unavailable
				class:single
				bind:this={container}
				role="region"
				aria-label={variant === 'heat'
					? 'Map of jobs by locality. The same localities and their jobs are in the table.'
					: single
						? 'Map showing where this message was placed. The location is also described in the details.'
						: 'Map of located messages. The same messages are listed below the map.'}
				data-testid="map"
				data-ready={unavailable ? 'unavailable' : ready}
				data-drawn={drawn || undefined}
				data-view={view || undefined}
				data-layers={stacked || undefined}
				data-marker={marker || undefined}
				data-stations={atStations || undefined}
				data-station-at={stationAt || undefined}
			>
				{#if unavailable}
					<p>
						This browser can't show the map (it needs WebGL, which may be turned off).
						{variant === 'heat' ? 'The localities are in the table.' : single ? 'The location is described in the details.' : 'The located messages are listed below.'}
					</p>
				{/if}
			</div>
			{#if ready}
				<span class="fs has-tip" class:tip-off={tipOff || open} onpointerleave={() => (tipOff = false)} onfocusout={() => (tipOff = false)}>
					<button
						bind:this={button}
						type="button"
						class="secondary"
						class:icon-button={!open}
						aria-label={open ? 'Exit full screen' : 'Full screen map'}
						onclick={() => (open ? exit() : enter())}
						><Icon name={open ? 'exitfullscreen' : 'fullscreen'} />{#if open}Exit full screen{/if}</button
					>
					<span class="tooltip" aria-hidden="true">Full screen map</span>
				</span>
				{#if areaLayers.length || stationsOn || key.length}
					<!-- svelte-ignore a11y_no_static_element_interactions (Escape closes the panel and hides the tooltip: WCAG 1.4.13) -->
					<div class="layers" bind:this={layersBox} onkeydown={layersKey}>
						<span
							class="layers-control has-tip"
							class:tip-off={layersTipOff || layersOpen}
							onpointerleave={() => (layersTipOff = false)}
							onfocusout={() => (layersTipOff = false)}
						>
							<button
								bind:this={layersButton}
								type="button"
								class="secondary icon-button"
								aria-label="Map layers"
								aria-expanded={layersOpen}
								aria-controls="{uid}-layers"
								data-testid="map-layers"
								onclick={() => openLayers(!layersOpen)}><Icon name="layers" /></button
							>
							<span class="tooltip" aria-hidden="true">Map layers</span>
						</span>
						<fieldset class="layers-panel" id="{uid}-layers" bind:this={layersPanel} hidden={!layersOpen} data-testid="map-layers-panel">
							<legend>Map layers</legend>
							{#each areaLayers as l (l.id)}
								<label class="layer"
									><input
										type="checkbox"
										checked={areaShown(l.id)}
										data-layer={l.id}
										data-drawn={areasDrawn[l.id] ?? 0}
										data-labels={areasLabelled[l.id] ?? ''}
										onchange={(e) => showArea(l.id, e.currentTarget.checked)}
									/><span class="swatch" data-outline={l.outline} aria-hidden="true"></span>{l.label} outlines</label
								>
							{/each}
							{#if stationsOn}
								<label class="layer"
									><input
										type="checkbox"
										checked={stationsShown()}
										data-testid="map-stations-layer"
										data-fill={stationsFill || undefined}
										data-drawn={stationsDrawn}
										data-names={stationsNamed}
										data-labels={stationsLabelled}
										onchange={(e) => showStations(e.currentTarget.checked)}
									/><span class="station-swatch" aria-hidden="true"></span>Stations</label
								>
							{/if}
							{#if key.length}
								<!-- R35l: what the marks for the pages mean, only those on the map. -->
								<p class="key-title" id="{uid}-key">Key</p>
								<ul class="key" aria-labelledby="{uid}-key" data-testid="map-key">
									{#each key as k (k.id)}
										<li data-key={k.id}
											><span class="mark" data-mark={k.id} data-priority={k.priority} aria-hidden="true"
												>{#if k.id === 'cluster'}<span class="count">3</span>{:else if k.id === 'station'}<span class="dot"></span>{/if}</span
											>{k.label}</li
										>
									{/each}
								</ul>
							{/if}
						</fieldset>
					</div>
				{/if}
			{/if}
		</div>
	</div>
</div>

<style>
	.map {
		height: var(--map-height);
		min-height: var(--map-min-height);
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius);
		overflow: hidden;
		background: var(--surface);
	}
	.single {
		height: var(--map-height-small);
		min-height: 0;
		border: var(--border-width) solid var(--border);
		border-radius: var(--radius-small);
	}
	.unavailable {
		height: auto;
		min-height: 0;
		padding: var(--space-md);
	}
	/* R35f: while the overlay is away, its room stays, so nothing behind it moves. */
	.slot.away {
		height: var(--map-height);
		min-height: var(--map-min-height);
	}
	.slot.away.small {
		height: var(--map-height-small);
		min-height: 0;
	}
	.stage {
		position: relative;
	}
	/* Full screen, either way: the strip, then the map filling the rest. */
	.frame.open {
		display: flex;
		flex-direction: column;
		background: var(--bg);
		color: var(--fg);
	}
	/* The overlay: the whole viewport as it is now (dynamic viewport height),
	   inside the safe areas, above the page's header and bottom bar. */
	.frame.overlay {
		position: fixed;
		inset: 0;
		z-index: var(--layer-overlay);
		height: var(--full-height);
		padding: env(safe-area-inset-top) env(safe-area-inset-right) env(safe-area-inset-bottom) env(safe-area-inset-left);
	}
	.strip {
		margin: 0;
		padding: var(--space-xs) var(--space-md);
		background: var(--surface);
		border-bottom: var(--border-width) solid var(--border);
		font-size: var(--text-sm);
		font-weight: var(--weight-strong);
		line-height: var(--leading-tight);
		white-space: nowrap;
		overflow: hidden;
		text-overflow: ellipsis;
	}
	.open .stage {
		display: flex;
		flex: 1 1 auto;
		min-height: 0;
	}
	.open .map {
		flex: 1 1 auto;
		height: auto;
		min-height: 0;
		border: 0;
		border-radius: 0;
	}
	/* The button: the map's top-left corner (zoom is top right, the credit
	   bottom right), its tooltip opening to the right, inside the map. */
	.fs {
		position: absolute;
		top: var(--space-sm);
		left: var(--space-sm);
		z-index: var(--layer-content);
	}
	.fs > .tooltip {
		left: 0;
		transform: none;
	}
	/* R88c: the layers control, one icon button under the full-screen button:
	   in sight at the top of the map on a phone, where the bottom bar may
	   cover its foot. Its panel opens beside it, inside the map, as wide as
	   its labels need and no wider than the map leaves, scrolling if there
	   are more layers than fit: the rest of the map stays in sight. */
	.layers {
		display: contents;
	}
	.layers-control {
		position: absolute;
		left: var(--space-sm);
		top: calc(var(--space-sm) + var(--target) + var(--space-xs));
		z-index: var(--layer-content);
	}
	.layers-control > .tooltip {
		left: 0;
		transform: none;
	}
	.layers-panel {
		position: absolute;
		left: calc(var(--space-sm) + var(--target) + var(--space-xs));
		top: calc(var(--space-sm) + var(--target) + var(--space-xs));
		z-index: var(--layer-content);
		width: max-content;
		max-width: calc(100% - var(--target) - var(--space-xs) - 2 * var(--space-sm));
		max-height: calc(100% - var(--target) - var(--space-xs) - 2 * var(--space-sm));
		overflow-y: auto;
		margin: 0;
		padding: var(--space-xs) var(--space-sm);
		background: var(--surface-2);
		color: var(--fg);
		border: var(--border-width) solid var(--control-border);
		border-radius: var(--radius);
		box-shadow: var(--map-layers-shadow);
	}
	.layers-panel[hidden] {
		display: none;
	}
	.layers-panel legend {
		float: left;
		width: 100%;
		padding: var(--space-2xs) 0;
		font-size: var(--text-sm);
		font-weight: var(--weight-strong);
	}
	.layer {
		clear: both;
		display: flex;
		align-items: center;
		gap: var(--space-xs);
		min-height: var(--target);
		font-size: var(--text-sm);
		cursor: pointer;
	}
	/* R35g: the credits, bottom right: the credit line (when open) and the
	   "Map credits" button beside it, in the app's look, not MapLibre's. */
	.map :global(.maplibregl-ctrl-attrib.credits) {
		display: flex;
		align-items: flex-end;
		gap: var(--space-xs);
		min-height: 0;
		margin: 0 var(--space-sm) var(--space-sm) 0;
		padding: 0;
		background: transparent;
		border-radius: 0;
		color: var(--fg);
		font: inherit;
	}
	.map :global(.credits .maplibregl-ctrl-attrib-inner) {
		max-width: var(--map-credits-width);
		padding: var(--space-2xs) var(--space-sm);
		background: var(--surface-2);
		color: var(--fg);
		border: var(--border-width) solid var(--control-border);
		border-radius: var(--radius-small);
		font-family: var(--font-ui);
		font-size: var(--text-xs);
		line-height: var(--leading-tight);
		box-shadow: var(--map-layers-shadow);
	}
	.map :global(.credits .maplibregl-ctrl-attrib-inner a) {
		color: var(--fg);
		text-decoration: underline;
	}
	.map :global(.credits .credits-button) {
		flex: none;
	}
	/* A sample of the layer's outline, the key to which line is which. */
	.swatch {
		display: inline-block;
		flex: none;
		width: var(--space-lg);
		border-top: var(--map-area-solid-stroke) solid var(--map-area-solid-line);
	}
	.swatch[data-outline='dashed'] {
		border-top: var(--map-area-dashed-stroke) dashed var(--map-area-dashed-line);
	}
	.swatch[data-outline='dotted'] {
		border-top: var(--map-area-dotted-stroke) dotted var(--map-area-dotted-line);
	}
	/* R35l: the key, under the layers: each mark as the map draws it (the
	   same tokens), in the room an outline's sample takes, then its words. */
	.key-title {
		clear: both;
		margin: 0;
		padding: var(--space-xs) 0 var(--space-2xs);
		border-top: var(--border-width) solid var(--border);
		font-size: var(--text-sm);
		font-weight: var(--weight-strong);
	}
	.layers-panel > legend + .key-title {
		border-top: 0;
	}
	.key {
		margin: 0;
		padding: 0;
		list-style: none;
	}
	.key li {
		display: flex;
		align-items: center;
		gap: var(--space-xs);
		min-height: var(--space-lg);
		padding-block: var(--space-2xs);
		font-size: var(--text-sm);
	}
	.mark {
		display: inline-flex;
		flex: none;
		align-items: center;
		justify-content: center;
		width: var(--space-lg);
		height: var(--space-lg);
		color: var(--accent);
	}
	.mark[data-priority='Emergency'] {
		color: var(--emergency-bg);
	}
	.mark[data-priority='Non-emergency'] {
		color: var(--nonemergency-bg);
	}
	.mark[data-priority='Admin'] {
		color: var(--admin-bg);
	}
	/* A page's point: a filled circle with the background's edge. */
	.mark::before {
		content: '';
		box-sizing: border-box;
		width: calc(2 * var(--map-point-radius));
		height: calc(2 * var(--map-point-radius));
		border-radius: 50%;
		background: currentColor;
		border: var(--map-stroke) solid var(--bg);
	}
	/* The street only: a ring filled with the background. */
	.mark[data-mark='approximate']::before {
		background: var(--bg);
		border: var(--map-ring-stroke) solid currentColor;
	}
	/* Pages close together: a numbered circle. */
	.mark[data-mark='cluster']::before,
	.mark[data-mark='station']::before {
		display: none;
	}
	.mark[data-mark='cluster'] {
		border-radius: 50%;
		background: var(--accent);
		border: var(--map-stroke) solid var(--bg);
		box-sizing: content-box;
		width: calc(2 * var(--map-cluster-radius-small));
		height: calc(2 * var(--map-cluster-radius-small));
		margin-inline: calc((var(--space-lg) - 2 * var(--map-cluster-radius-small)) / 2 - var(--map-stroke));
	}
	.count {
		color: var(--bg);
		font-size: var(--text-xs);
		font-weight: var(--weight-strong);
		line-height: var(--leading-tight);
	}
	/* A page at its station: a ring round a small dot. */
	.mark[data-mark='station'] {
		box-sizing: border-box;
		width: calc(2 * var(--map-station-ring));
		height: calc(2 * var(--map-station-ring));
		margin-inline: calc((var(--space-lg) - 2 * var(--map-station-ring)) / 2);
		border-radius: 50%;
		border: var(--map-stroke) solid currentColor;
	}
	.dot {
		box-sizing: content-box;
		width: calc(2 * var(--map-station-dot));
		height: calc(2 * var(--map-station-dot));
		border-radius: 50%;
		background: currentColor;
		border: var(--map-stroke) solid var(--bg);
	}
	/* R35k: the station's square, as the map draws it, centred in the room
	   an outline's sample takes. */
	.station-swatch {
		flex: none;
		box-sizing: content-box;
		width: var(--map-station-size);
		height: var(--map-station-size);
		margin-inline: calc((var(--space-lg) - var(--map-station-size)) / 2 - var(--map-stroke));
		background: var(--map-station-fill);
		border: var(--map-stroke) solid var(--map-station-outline);
	}
</style>
