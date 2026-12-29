import { createRouter, useNavigate } from "@solidjs/router";
import { DevicesPage } from "./components/DevicesPage";
import { SettingsPage } from "./components/SettingsPage";

function UnknownPage() {
  useNavigate()("/", { replace: true });
  return null;
}

export const Router = createRouter({
  routes: [
    { path: "/", component: DevicesPage },
    { path: "/settings", component: SettingsPage },
    { path: "*404", component: UnknownPage },
  ],
});
