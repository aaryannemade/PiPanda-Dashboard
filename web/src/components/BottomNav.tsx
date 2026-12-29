import { Icon } from "./Icon";

/** The router marks the link of the open page with `aria-current`. */
export function BottomNav() {
  return (
    <nav class="bottom-nav" aria-label="Primary navigation">
      <a href="/"><Icon name="printer" size={28} /><span>Devices</span></a>
      <button type="button" disabled title="Models — coming soon">
        <Icon name="cube" size={28} /><span>Models</span>
      </button>
      <a href="/settings"><Icon name="settings" size={28} /><span>Settings</span></a>
    </nav>
  );
}
