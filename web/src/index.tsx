import { render } from "@solidjs/web";
import App from "./App";
import { Router } from "./router";
import "@fontsource/dm-sans/latin-400.css";
import "@fontsource/dm-sans/latin-500.css";
import "@fontsource/dm-sans/latin-600.css";
import "@fontsource/manrope/latin-500.css";
import "@fontsource/manrope/latin-600.css";
import "@fontsource/manrope/latin-700.css";
import "./styles.css";

const root = document.getElementById("root");

if (!root) throw new Error("Missing #root element");

render(() => <Router>{(props) => <App>{props.children}</App>}</Router>, root);
