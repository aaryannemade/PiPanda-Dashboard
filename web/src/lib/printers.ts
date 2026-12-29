import { createContext, type Accessor } from "solid-js";
import type { Printer } from "../types";

/** What the pages share while one user is signed in. */
export interface Printers {
  /** Undefined until the first load. */
  list: Accessor<Printer[] | undefined>;
  error: Accessor<string | undefined>;
  reload: () => void;
  /** Whether the cookie for the camera and print images is set. */
  mediaReady: Accessor<boolean>;
}

export const PrintersContext = createContext<Printers>();
