import { Fragment, h } from 'preact';
import { useBackLayer } from './back-layers.js';
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'preact/hooks';
import htm from 'htm';
import { useDialogFocus } from './dialog-focus.js';
import { isTopmostOverlay } from './overlay-stack.js';
import { DialogResizer, useDialogResize } from './dialog-resize.js';
import {
  ViewerDisplayButtons, ZOOM_STEP, clamp, useTouchZoom, useViewerDisplay, useZoomGestures,
} from './viewer-controls.js';

import { VideoPoster, PlayerState, formatDuration } from './video-preview-content.js';
import { attachmentNavigationStep, previewAttachments } from './attachment-navigation.js';
import { attachmentSize } from './human-attachments.js';
import { Chevron } from './chevron-icon.js';
import { messageFileSource } from './attachment-source.js';

const html = htm.bind(h);

// Zoom is a scale against the image's own pixels (1 = one image pixel per CSS
// pixel), so the percentage the footer shows is the one that matters when
// inspecting a screenshot. `null` means "fit": the largest scale that shows the
// whole image without upscaling it, recomputed as the stage resizes.
const MIN_SCALE = 0.05;
const MAX_SCALE = 16;

function safeIDPart(value) {
  return String(value ?? '').replace(/[^a-zA-Z0-9_-]/g, '-');
}

function PreviewState({ state, why }) {
  if (state === 'checking' || state === 'loading') {
    return html`<div class="image-preview-state" role="status">Loading preview…</div>`;
  }
  if (state === 'gone') {
    return html`<div class="image-preview-state" role="alert">
      <strong>This attachment is no longer available.</strong>
      <span>The stored file was removed before it could be previewed.</span>
    </div>`;
  }
  if (state === 'error') {
    return html`<div class="image-preview-state" role="alert">
      <strong>Preview unavailable.</strong>
      <span>${why || 'The file may be damaged or no longer available. Download the original to inspect it.'}</span>
    </div>`;
  }
  return null;
}


// useStageBox reports the stage's content box, which is what "fit" fits into.
// It follows the dialog through a resize-grip drag, maximize and fullscreen.
function useStageBox(stageRef, open) {
  const [box, setBox] = useState(null);
  useEffect(() => {
    const stage = stageRef.current;
    if (!open || !stage) return undefined;
    const measure = () => {
      const style = typeof getComputedStyle === 'function' ? getComputedStyle(stage) : {};
      const pad = (side) => parseFloat(style[`padding${side}`]) || 0;
      const w = (stage.clientWidth || 0) - pad('Left') - pad('Right');
      const hgt = (stage.clientHeight || 0) - pad('Top') - pad('Bottom');
      setBox((prev) => (prev && prev.w === w && prev.h === hgt ? prev : { w, h: hgt }));
    };
    measure();
    if (typeof ResizeObserver !== 'function') return undefined;
    const observer = new ResizeObserver(measure);
    observer.observe(stage);
    return () => observer.disconnect();
  }, [open, stageRef]);
  return box;
}

// ImageAttachmentPreview is a notification file's thumbnail (or a video's
// poster) in its attachment card, on both the quick notification drawer and
// Messages; a click opens the media viewer on it.
export function ImageAttachmentPreview({ messageID, attachment: launcherAttachment, siblings = [], surface = 'attachment', videoTrigger = false, audioTrigger = false }) {
  const [open, setOpen] = useState(false);
  const wanted = audioTrigger ? launcherAttachment?.audio && !launcherAttachment?.video
    : videoTrigger ? launcherAttachment?.video : launcherAttachment?.previewable;
  if (!wanted) return null;
  const source = messageFileSource(messageID);
  const thumb = source.href(launcherAttachment);
  if (audioTrigger) {
    // No thumbnail to fetch: a still card with the audio glyph, which opens
    // the player (it never starts playing by itself).
    return html`<${Fragment}>
      <button data-ui-exempt type="button" class="human-attachment-preview-trigger audio-preview-trigger"
        onClick=${() => setOpen(true)} aria-label=${`Listen to ${launcherAttachment.filename || 'attachment'}`}>
        <span class="human-attachment-preview-thumb audio-preview-thumb" aria-hidden="true"><${AudioGlyph} /></span>
        <span class="human-attachment-preview-label">Listen</span>
      </button>
      ${open && html`<${MediaViewer} source=${source} attachment=${launcherAttachment} siblings=${siblings}
        surface=${surface} onClose=${() => setOpen(false)} />`}
    </${Fragment}>`;
  }
  return html`<${Fragment}>
    <button data-ui-exempt type="button" class=${`human-attachment-preview-trigger${videoTrigger ? ' video-preview-trigger' : ''}`}
      onClick=${() => setOpen(true)} aria-label=${`${videoTrigger ? 'Play' : 'Preview'} ${launcherAttachment.filename || 'attachment'}`}>
      ${videoTrigger ? html`<${VideoPoster} href=${thumb} />
        <span class="video-preview-play" aria-hidden="true">▶</span>`
        : html`<img class="human-attachment-preview-thumb" src=${thumb} alt="" loading="lazy" decoding="async" />`}
      <span class="human-attachment-preview-label">${videoTrigger ? 'Play' : 'Preview'}</span>
    </button>
    ${open && html`<${MediaViewer} source=${source} attachment=${launcherAttachment} siblings=${siblings}
      surface=${surface} onClose=${() => setOpen(false)} />`}
  </${Fragment}>`;
}

// AudioGlyph is the audio file's mark (a note), on the card and in the player.
export function AudioGlyph() {
  return html`<svg class="audio-glyph" viewBox="0 0 24 24" fill="none" stroke="currentColor" stroke-width="1.8"
    stroke-linecap="round" stroke-linejoin="round" aria-hidden="true">
    <path d="M9 18V5l12-2v13" /><circle cx="6" cy="18" r="3" /><circle cx="18" cy="16" r="3" /></svg>`;
}

// MediaViewer is the attachment viewer for images, videos and audio: the dialog
// itself, open while it is mounted, on `attachment` among `siblings` (the
// files it steps through with ‹ ›, those with a media viewer). `source`
// (attachment-source.js) says where the files are read from: a message's
// download routes, or a task's files through the board's api. onClose runs
// on ×, Escape or a backdrop click.
//
// Zooming sizes the image in layout (width/height), not with a transform, so
// the stage's scroll range is exactly the zoomed image and centring it with
// auto margins stays safe when it overflows. Every zoom keeps one point still:
// the pointer for a pinch / Ctrl+wheel / double-click, the middle otherwise.
export function MediaViewer({ source, attachment: launcherAttachment, siblings = [], surface = 'attachment', downloadTitle = 'Download this agent-published file', onClose, routed = false }) {
  const [selected, setSelected] = useState(null);
  const items = previewAttachments(siblings.length ? siblings : [launcherAttachment]);
  const attachment = items[selected] || launcherAttachment;
  const index = items.indexOf(attachment);
  const video = Boolean(attachment?.video);
  // An audio file gets the player without a picture. It never autoplays.
  const audio = !video && Boolean(attachment?.audio);
  // player: a native media element owns the stage (no zoom, no pan, plain
  // arrows seek).
  const player = video || audio;
  const [meta, setMeta] = useState(null);
  const open = true;
  const [loadState, setLoadState] = useState('idle');
  const [why, setWhy] = useState('');
  const [natural, setNatural] = useState(null);
  const [scale, setScale] = useState(null);
  const [panning, setPanning] = useState(false);
  const overlayRef = useRef(null);
  const closeRef = useRef(null);
  const stageRef = useRef(null);
  const imageRef = useRef(null);
  // The anchor a pending zoom must restore once the new size is laid out.
  const anchorRef = useRef(null);
  const href = attachment ? source.href(attachment) : '';
  const fileKey = `${source.key}:${attachment?.id ?? ''}:${attachment?.url || ''}`;
  const shownKey = useRef('');
  shownKey.current = fileKey;
  // fail says that the file does not show, and why where the source knows.
  const fail = async () => {
    if (source.why) {
      const reason = await source.why(attachment);
      if (shownKey.current !== fileKey) return;
      setWhy(reason);
    }
    setLoadState('error');
  };
  const filename = attachment?.filename || 'attachment';
  // Several previews can share a message, so the attachment id keeps the
  // dialog's labelling ids unique.
  const titleID = `image-preview-title-${surface}-${safeIDPart(source.key)}-${safeIDPart(attachment?.id ?? 0)}`;
  const detailsID = `${titleID}-details`;

  const onCloseRef = useRef(onClose);
  onCloseRef.current = onClose;
  const close = useCallback(() => { onCloseRef.current?.(); }, []);
  useBackLayer(true, close, { routed });
  const { dialogRef } = useDialogFocus({
    open,
    initialFocusRef: closeRef,
    onEscape: close,
    shouldHandle: () => isTopmostOverlay(overlayRef.current),
  });
  const { dialogStyle, resizerProps } = useDialogResize({
    dialogRef,
    // One media dialog keeps one size regardless of which thumbnail opens it.
    // Reuse the image key to retain existing saved image-viewer sizes.
    prefKey: 'tclaude.dash.attachmentViewer.image.size',
  });
  const topmost = () => isTopmostOverlay(overlayRef.current);
  const view = useViewerDisplay({ dialogRef, open, shouldHandle: topmost });
  const stageBox = useStageBox(stageRef, open);

  const fitScale = natural && stageBox && stageBox.w > 0 && stageBox.h > 0
    ? Math.min(1, stageBox.w / natural.w, stageBox.h / natural.h)
    : 1;
  const effective = scale ?? fitScale;
  // Read by the gesture handlers, which can fire several times between renders:
  // each must compound on the last request, not on the last render.
  const effectiveRef = useRef(effective);
  effectiveRef.current = effective;
  const fitRef = useRef(fitScale);
  fitRef.current = fitScale;

  const zoomTo = useCallback((compute, point = null) => {
    if (!natural) return;
    const from = effectiveRef.current;
    const to = compute === 'fit' ? null : clamp(compute(from), MIN_SCALE, MAX_SCALE);
    const target = to ?? fitRef.current;
    if (Math.abs(target - from) < 1e-4) {
      // Nothing moves, so there is no anchor to restore — but "fit" still
      // switches the mode, so it keeps tracking later resizes.
      if (to === null) setScale(null);
      return;
    }
    const stage = stageRef.current;
    const image = imageRef.current;
    if (stage && image && !anchorRef.current && image.offsetWidth > 0) {
      const rect = stage.getBoundingClientRect();
      const px = point ? clamp(point.x - rect.left, 0, stage.clientWidth) : stage.clientWidth / 2;
      const py = point ? clamp(point.y - rect.top, 0, stage.clientHeight) : stage.clientHeight / 2;
      anchorRef.current = {
        px, py,
        ux: (stage.scrollLeft + px - image.offsetLeft) / image.offsetWidth,
        uy: (stage.scrollTop + py - image.offsetTop) / image.offsetHeight,
      };
    }
    effectiveRef.current = target;
    setScale(to);
  }, [natural]);

  useLayoutEffect(() => {
    const anchor = anchorRef.current;
    anchorRef.current = null;
    const stage = stageRef.current;
    const image = imageRef.current;
    if (!anchor || !stage || !image) return;
    stage.scrollLeft = image.offsetLeft + anchor.ux * image.offsetWidth - anchor.px;
    stage.scrollTop = image.offsetTop + anchor.uy * image.offsetHeight - anchor.py;
  }, [effective]);

  useZoomGestures({
    targetRef: dialogRef,
    enabled: open && !player && loadState === 'ready',
    shouldHandle: topmost,
    onZoom: (factor, point) => zoomTo((value) => value * factor, point),
    onKey: (action) => {
      if (action === 'in') zoomTo((value) => value * ZOOM_STEP);
      else if (action === 'out') zoomTo((value) => value / ZOOM_STEP);
      else zoomTo('fit');
    },
  });

  // A pinch zooms about the fingers; a double tap toggles the zoom as a
  // double click on the image does (see toggleZoomAt below), anywhere on the
  // stage, since a fitted image can be a small target. One finger scrolls
  // the stage natively.
  useTouchZoom({
    targetRef: stageRef,
    enabled: open && !player && loadState === 'ready',
    shouldHandle: topmost,
    onZoom: (factor, point) => zoomTo((value) => value * factor, point),
    onDoubleTap: (point) => toggleZoomAt(point),
  });

  const navigate = (step) => {
    if (items.length < 2) return;
    setSelected((Math.max(0, index) + step + items.length) % items.length);
  };
  useEffect(() => {
    if (!open || items.length < 2) return undefined;
    const onKeyDown = (event) => {
      if (!topmost()) return;
      const step = attachmentNavigationStep(event, player);
      if (!step) return;
      event.preventDefault();
      navigate(step);
    };
    document.addEventListener('keydown', onKeyDown);
    return () => document.removeEventListener('keydown', onKeyDown);
  }, [open, player, index, siblings]);

  useEffect(() => {
    if (!open) return undefined;
    let active = true;
    setLoadState('checking');
    setWhy('');
    setScale(null);
    setNatural(null);
    setMeta(null);
    anchorRef.current = null;
    if (stageRef.current) { stageRef.current.scrollLeft = 0; stageRef.current.scrollTop = 0; }
    // The source's check: a HEAD on a message's route, or reading a task's
    // file into a blob: URL that href() then returns.
    source.check(attachment).then((state) => {
      if (!active) return;
      if (state === 'ready') setLoadState(player ? 'ready' : 'loading');
      else if (state === 'gone') setLoadState('gone');
      else void fail();
    });
    return () => { active = false; };
  }, [fileKey, open, player]);

  // Double-click toggles between fit and a closer look at the clicked point:
  // actual pixels for an image that fit had to shrink, double size otherwise.
  const toggleZoomAt = (point) => {
    if (scale !== null) zoomTo('fit', point);
    else zoomTo(() => (fitScale < 1 ? 1 : fitScale * 2), point);
  };
  const onImageDoubleClick = (event) => {
    toggleZoomAt({ x: event.clientX, y: event.clientY });
  };

  // Drag to pan with the mouse once the image overflows the stage. Touch and
  // pen keep the stage's native scrolling.
  const onStagePointerDown = (event) => {
    const stage = stageRef.current;
    if (event.button !== 0 || event.pointerType !== 'mouse' || !stage) return;
    if (stage.scrollWidth <= stage.clientWidth && stage.scrollHeight <= stage.clientHeight) return;
    // A press on the stage's own scrollbar belongs to the scrollbar: panning
    // from it would drag the content against the thumb.
    const rect = stage.getBoundingClientRect();
    if (event.clientX - rect.left >= stage.clientWidth || event.clientY - rect.top >= stage.clientHeight) return;
    event.preventDefault();
    stage.focus?.({ preventScroll: true });
    const startX = event.clientX, startY = event.clientY;
    const startLeft = stage.scrollLeft, startTop = stage.scrollTop;
    stage.setPointerCapture?.(event.pointerId);
    setPanning(true);
    const onMove = (moveEvent) => {
      stage.scrollLeft = startLeft - (moveEvent.clientX - startX);
      stage.scrollTop = startTop - (moveEvent.clientY - startY);
    };
    const onUp = () => {
      stage.removeEventListener('pointermove', onMove);
      stage.removeEventListener('pointerup', onUp);
      stage.removeEventListener('pointercancel', onUp);
      if (stage.hasPointerCapture?.(event.pointerId)) stage.releasePointerCapture?.(event.pointerId);
      setPanning(false);
    };
    stage.addEventListener('pointermove', onMove);
    stage.addEventListener('pointerup', onUp);
    stage.addEventListener('pointercancel', onUp);
  };

  if (!attachment) return null;

  const pannable = Boolean(natural && stageBox
    && (natural.w * effective > stageBox.w + 0.5 || natural.h * effective > stageBox.h + 0.5));
  const imageStyle = natural
    ? { width: `${natural.w * effective}px`, height: `${natural.h * effective}px` }
    : undefined;
  const ready = loadState === 'ready';
  const duration = meta ? formatDuration(meta.duration) : '';
  const metaDetails = meta ? [meta.w ? `${meta.w}×${meta.h}` : '', duration].filter(Boolean).map((part) => ` · ${part}`).join('') : '';

  return html`<div ref=${overlayRef} class=${`modal-overlay show image-preview-overlay${video ? ' video-preview-overlay' : audio ? ' audio-preview-overlay' : ''}`}
      onMouseDown=${(event) => {
        if (event.target === event.currentTarget && isTopmostOverlay(overlayRef.current)) {
          event.preventDefault();
          close();
        }
      }}>
      <div ref=${dialogRef} class=${`image-preview-dialog${video ? ' video-preview-dialog' : audio ? ' audio-preview-dialog' : ''}`} role="dialog" aria-modal="true"
        aria-labelledby=${titleID} aria-describedby=${detailsID} style=${dialogStyle}
        data-display=${view.display}>
        <header class="image-preview-header">
          <div class="image-preview-heading">
            <h2 id=${titleID}>${filename}</h2>
            <span id=${detailsID}>${attachment.content_type || 'image'} · ${attachmentSize(attachment.size_bytes)}${natural ? ` · ${natural.w}×${natural.h}` : ''}${metaDetails}</span>
          </div>
          <div class="image-preview-header-actions">
            ${items.length > 1 && html`<div role="group" class="attachment-preview-nav" aria-label="Message attachments">
              <button data-ui-exempt type="button" class="viewer-display-button attachment-preview-step"
                onClick=${() => navigate(-1)} aria-label="Previous attachment"
                title=${player ? 'Previous attachment (Shift+Left)' : 'Previous attachment (Left or Shift+Left)'}><${Chevron} dir="left" /></button>
              <span class="attachment-preview-position" role="status" aria-live="polite" aria-atomic="true">${index + 1} of ${items.length}</span>
              <button data-ui-exempt type="button" class="viewer-display-button attachment-preview-step"
                onClick=${() => navigate(1)} aria-label="Next attachment"
                title=${player ? 'Next attachment (Shift+Right)' : 'Next attachment (Right or Shift+Right)'}><${Chevron} dir="right" /></button>
            </div>`}
            ${loadState !== 'gone' && href && html`<a class="image-preview-download" href=${href} download=${filename}
              title=${downloadTitle}>Download</a>`}
            <${ViewerDisplayButtons} ...${view} />
            <button data-ui-exempt ref=${closeRef} type="button" class="image-preview-close"
              onClick=${close} aria-label=${video ? 'Close video player' : audio ? 'Close audio player' : 'Close image preview'} title="Close (Esc)">×</button>
          </div>
        </header>
        <div ref=${stageRef} class=${`image-preview-stage${video ? ' video-preview-stage' : audio ? ' audio-preview-stage' : ''}`} data-pannable=${!player && pannable} data-panning=${panning}
          tabIndex="0" role="region" onPointerDown=${player ? undefined : onStagePointerDown}
          aria-label=${video ? 'Video player' : audio ? 'Audio player' : 'Image canvas; pinch, Ctrl+scroll or + and − to zoom; drag or scroll to pan'}>
          ${player ? html`<${PlayerState} state=${loadState} why=${why} kind=${audio ? 'audio' : 'video'} />` : html`<${PreviewState} state=${loadState} why=${why} />`}
          ${audio && ready && html`<div class="audio-preview-card ui-card">
            <span class="audio-preview-icon" aria-hidden="true"><${AudioGlyph} /></span>
            <span class="audio-preview-name">${filename}</span>
            <span class="audio-preview-meta">${[attachmentSize(attachment.size_bytes), duration].filter(Boolean).join(' · ')}</span>
            <audio key=${href} class="audio-preview-audio" src=${href} controls preload="metadata" aria-label=${filename}
              onLoadedMetadata=${(event) => setMeta({ duration: event.currentTarget.duration })}
              onError=${fail}></audio>
          </div>`}
          ${video && ready && html`<video key=${href} class="video-preview-video" src=${href}
            controls autoplay playsInline preload="auto" aria-label=${filename}
            onLoadedMetadata=${(event) => {
              const { videoWidth: w, videoHeight: h, duration } = event.currentTarget;
              setMeta({ w, h, duration });
            }} onError=${fail}></video>`}
          ${!player && (loadState === 'loading' || ready) && html`<img key=${href} ref=${imageRef}
            class="image-preview-image" src=${href} alt=${filename} draggable="false"
            data-sized=${Boolean(natural)} style=${imageStyle}
            onDblClick=${onImageDoubleClick}
            onLoad=${(event) => {
              const { naturalWidth: w, naturalHeight: hgt } = event.currentTarget;
              if (w > 0 && hgt > 0) setNatural({ w, h: hgt });
              setLoadState('ready');
            }}
            onError=${fail} />`}
        </div>
        ${!player && html`<footer class="image-preview-footer">
          <span class="image-preview-footer-file">${filename}</span>
          <span class="image-preview-footer-size">${attachmentSize(attachment.size_bytes)}</span>
          <span class="grow"></span>
          <span class="image-preview-zoom-label">Zoom</span>
          <button data-ui-exempt type="button" onClick=${() => zoomTo((value) => value / ZOOM_STEP)}
            disabled=${!ready || effective <= MIN_SCALE} aria-label="Zoom out" title="Zoom out (−)">−</button>
          <button data-ui-exempt type="button" class="image-preview-zoom-value" onClick=${() => zoomTo('fit')}
            disabled=${!ready} aria-label="Zoom level; fit to the viewer"
            title="Fit to the viewer (0)">${Math.round(effective * 100)}%</button>
          <button data-ui-exempt type="button" onClick=${() => zoomTo((value) => value * ZOOM_STEP)}
            disabled=${!ready || effective >= MAX_SCALE} aria-label="Zoom in" title="Zoom in (+)">+</button>
          <button data-ui-exempt type="button" onClick=${() => zoomTo('fit')} disabled=${!ready}
            aria-pressed=${scale === null} title="Fit the whole image in the viewer">Fit</button>
          <button data-ui-exempt type="button" onClick=${() => zoomTo(() => 1)} disabled=${!ready}
            aria-pressed=${scale !== null && Math.abs(scale - 1) < 1e-4}
            aria-label="Actual size" title="Actual size (100%)">1:1</button>
        </footer>`}
        <${DialogResizer} ...${resizerProps} label=${video ? 'Resize the video player' : audio ? 'Resize the audio player' : 'Resize the image viewer'} />
      </div>
    </div>`;
}
