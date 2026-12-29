import { isAdmin } from "../pocketbase";
import { Icon } from "./Icon";

interface EmptyDashboardProps {
  /** Printers exist, but all of them are turned off in Settings. */
  disabled: boolean;
  onOpenSettings: () => void;
}

export function EmptyDashboard(props: EmptyDashboardProps) {
  return (
    <section class="empty-dashboard panel">
      <Icon name="printer" size={40} />
      <h1>{props.disabled ? "All printers are turned off" : "No printer yet"}</h1>
      <p>
        {isAdmin()
          ? props.disabled ? "Turn one on in Settings." : "Sign in to Bambu Lab in Settings to add your printer."
          : "Ask an admin to add one."}
      </p>
      {isAdmin() && <button type="button" class="settings-button" onClick={props.onOpenSettings}>Open Settings</button>}
    </section>
  );
}
