import { Errored, For, Loading, Show, createMemo, createSignal, onSettled } from "solid-js";
import { Portal } from "@solidjs/web";
import { errorText, fetchMakerworldModel, makerworldCoverUrl } from "../api";
import type { MakerworldModel } from "../types";
import { Icon } from "./Icon";

interface ModelModalProps {
  /** The search hit that was tapped, shown immediately while detail loads. */
  model: MakerworldModel;
  onClose: () => void;
}

/**
 * MakerWorld descriptions are author-supplied HTML. This page also drives the
 * printer, so that markup is never rendered: the tags are dropped and only the
 * text is shown. `DOMParser` does not execute scripts or load subresources, so
 * parsing here is inert.
 */
function summaryText(html: string): string {
  if (!html) return "";
  const spaced = html
    .replace(/<br\s*\/?>/gi, "\n")
    .replace(/<\/(p|div|li|h[1-6]|tr)>/gi, "$&\n");
  const parsed = new DOMParser().parseFromString(spaced, "text/html");
  return (parsed.body.textContent ?? "").replace(/\n{3,}/g, "\n\n").trim();
}

/** The cover first, then the maker's gallery, without duplicates or empties. */
function galleryImages(cover: string, pictures: string[]): string[] {
  return [...new Set([cover, ...pictures].filter((url) => url !== ""))];
}

function formatCount(value: number): string {
  return value.toLocaleString();
}

function Gallery(props: { model: MakerworldModel; pictures: string[] }) {
  const [active, setActive] = createSignal(0);
  const images = createMemo(() => galleryImages(props.model.cover, props.pictures));

  return (
    <div class="model-gallery" aria-label="Model images">
      <div class="model-gallery-stage">
        <Show
          when={images()[active()]}
          fallback={<div class="model-cover-empty"><Icon name="cube" size={48} /></div>}
        >
          {(src) => (
            <img
              class={{ nsfw: props.model.nsfw }}
              src={makerworldCoverUrl(src(), 800)}
              alt={`Image ${active() + 1} of ${props.model.title}`}
              decoding="async"
            />
          )}
        </Show>
      </div>
      <Show when={images().length > 1}>
        <div class="model-gallery-thumbs">
          <For each={images()}>
            {(src, index) => (
              <button
                type="button"
                class={{ active: index() === active() }}
                aria-label={`Show image ${index() + 1}`}
                aria-current={index() === active() ? "true" : undefined}
                onClick={() => setActive(index())}
              >
                <img
                  class={{ nsfw: props.model.nsfw }}
                  src={makerworldCoverUrl(src, 160)}
                  alt=""
                  loading="lazy"
                  decoding="async"
                />
              </button>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

export function ModelModal(props: ModelModalProps) {
  const id = createMemo(() => props.model.id);
  const detail = createMemo(() => fetchMakerworldModel(id()));
  let closeButton: HTMLButtonElement | undefined;

  // Mirrors HomeAssistantModal: lock the page behind the dialog, trap Tab, and
  // give focus back to whatever opened it.
  onSettled(() => {
    const previousOverflow = document.body.style.overflow;
    const previousFocus = document.activeElement instanceof HTMLElement ? document.activeElement : undefined;
    const app = document.querySelector<HTMLElement>(".app-shell");
    const wasInert = app?.inert ?? false;
    document.body.style.overflow = "hidden";
    if (app) app.inert = true;
    closeButton?.focus();
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === "Escape") {
        props.onClose();
        return;
      }
      if (event.key !== "Tab") return;
      const modal = closeButton?.closest<HTMLElement>(".ha-modal");
      const focusable = modal?.querySelectorAll<HTMLElement>(
        'a[href], button:not(:disabled), input:not(:disabled), [tabindex]:not([tabindex="-1"])',
      );
      if (!focusable?.length) return;
      const first = focusable[0];
      const last = focusable[focusable.length - 1];
      if (event.shiftKey && document.activeElement === first) {
        event.preventDefault();
        last.focus();
      } else if (!event.shiftKey && document.activeElement === last) {
        event.preventDefault();
        first.focus();
      }
    };
    window.addEventListener("keydown", onKeyDown);
    return () => {
      document.body.style.overflow = previousOverflow;
      if (app) app.inert = wasInert;
      window.removeEventListener("keydown", onKeyDown);
      previousFocus?.focus();
    };
  });

  return (
    <Portal>
      <div class="ha-modal-backdrop" onClick={(event) => event.target === event.currentTarget && props.onClose()}>
        <section class="ha-modal model-modal" role="dialog" aria-modal="true" aria-labelledby="model-modal-title">
          <button
            ref={closeButton}
            type="button"
            class="model-modal-close"
            aria-label="Close model details"
            onClick={props.onClose}
          >
            <Icon name="close" size={18} />
          </button>

          <div class="model-modal-layout">
            {/* The cover is known already; the other pictures come with the detail. */}
            <Errored fallback={<Gallery model={props.model} pictures={[]} />}>
              <Loading fallback={<Gallery model={props.model} pictures={[]} />}>
                <Gallery model={props.model} pictures={detail().pictures} />
              </Loading>
            </Errored>

            <div class="model-modal-scroll">
              <header class="model-modal-heading">
                <span class="ha-modal-kicker">MakerWorld</span>
                <h2 id="model-modal-title">{props.model.title}</h2>
                <p class="model-modal-creator">{props.model.creator || "Unknown maker"}</p>
              </header>

              <div class="model-modal-stats">
                <span><Icon name="heart" size={15} />{formatCount(props.model.like_count)} likes</span>
                <span><Icon name="download" size={15} />{formatCount(props.model.download_count)} downloads</span>
                <span><Icon name="printer" size={15} />{formatCount(props.model.print_count)} prints</span>
              </div>

              <a
                class="settings-button model-modal-link"
                href={props.model.url}
                target="_blank"
                rel="noreferrer noopener"
              >
                <Icon name="external" size={16} />View on MakerWorld
              </a>
              <p class="model-modal-note">Downloading and slicing happen on MakerWorld; pipanda only browses.</p>

              <Errored fallback={(error) => <p class="settings-error" role="alert">{errorText(error())}</p>}>
                <Loading fallback={<p class="settings-muted" role="status">Loading model details...</p>}>
                  <Show when={detail().categories.length > 0}>
                    <p class="model-modal-meta">{detail().categories.join(" › ")}</p>
                  </Show>

                  <Show
                    when={summaryText(detail().summary_html)}
                    fallback={<p class="settings-muted">This model has no description.</p>}
                  >
                    {(text) => <p class="model-modal-summary">{text()}</p>}
                  </Show>

                  <Show when={detail().tags.length > 0}>
                    <ul class="model-tags" aria-label="Tags">
                      <For each={detail().tags}>{(tag) => <li>{tag}</li>}</For>
                    </ul>
                  </Show>

                  <dl class="model-modal-facts">
                    <Show when={detail().license}>
                      <div><dt>License</dt><dd>{detail().license}</dd></div>
                    </Show>
                    <div><dt>Print profiles</dt><dd>{formatCount(detail().instance_count)}</dd></div>
                    <div><dt>Comments</dt><dd>{formatCount(detail().comment_count)}</dd></div>
                  </dl>
                </Loading>
              </Errored>
            </div>
          </div>
        </section>
      </div>
    </Portal>
  );
}
