// HMI runtime.  Elements are bound to PLC tags with hmi-* attributes:
//
//   hmi-read="tag"       Show the tag's value.  Inputs and selects get their value set, everything
//                        else gets its text set (or data-value if it has that attribute).
//                        A select picks the matching option and takes on that option's class.
//                        A select without hmi-write is a read-only indicator.
//   hmi-write="tag"      Write the tag when Enter is pressed (input) or an option is picked (select).
//   hmi-momentary="tag"  Write hmi-press (default 1) while held and hmi-release (default 0) after.
//   hmi-toggle="tag"     Read the tag, and on click write whichever of press/release it isn't.
//   hmi-graph="tag"      Read the tag, but leave the display to whatever listens for hmi:update.
//
//   hmi-trend="Field"    On an iframe: show a historian graph of one or more (comma separated) of the
//                        fields it records.  hmi-hours, hmi-min, hmi-max and hmi-pencolor (also comma
//                        separated) set it up.  hmi-average smooths it over that many seconds.  The historian's address comes from the closest
//                        hmi-historian="http://host:port", normally on the body.
//                        Screens opened over https get the graphs through this server instead.
//
//   hmi-format="%.1f"    sprintf format for hmi-read.
//   hmi-prefix="PLC/Program:Main"
//                        Put in front of the tags that start with a "." on this element and everything
//                        inside of it, so ".Speed" is PLC/Program:Main.Speed.  Tags that don't start
//                        with a "." are already complete.
//                        A prefix that starts with a "." goes after the prefix it is inside of, so
//                        hmi-prefix=".Motor[1]" in there makes ".Speed" PLC/Program:Main.Motor[1].Speed.
//
// After each read an "hmi:update" event is fired with detail = {tag, value, text}.
// Classes set at runtime: hmi-stale (no good value for the tag) and hmi-error (last write failed).
var hmi = (function(){
	"use strict";

	var POLL_MS = 500;
	var TIMEOUT_MS = 5000;
	var RETRY_MAX_MS = 5000;
	var READ_ATTRS = ["hmi-read", "hmi-toggle", "hmi-graph"];
	var READ_SELECTOR = "[hmi-read],[hmi-toggle],[hmi-graph]";

	function sleep(ms){
		return new Promise(function(resolve){ setTimeout(resolve, ms); });
	}

	// The whole prefix for tags on an element.  It still starts with a "." if there is no complete prefix
	// for it to go after.  source_prefix in editor.go does the same thing for the source files.
	function prefix_of(element){
		var prefix = "";
		for (; element; element = element.parentElement){
			var part = element.getAttribute("hmi-prefix");
			if (!part) continue;
			prefix = part + prefix;
			if (!part.startsWith(".")) break;
		}
		return prefix;
	}

	// Get the full tag path from one of an element's attributes, or null if there isn't one.
	function tag_of(element, attr){
		var tag = element.getAttribute(attr);
		if (!tag) return null;
		return tag.startsWith(".") ? prefix_of(element) + tag : tag;
	}

	function read_tag_of(element){
		for (var attr of READ_ATTRS){
			if (element.hasAttribute(attr)) return tag_of(element, attr);
		}
		return null;
	}

	async function post(path, options){
		var abort = new AbortController();
		var timer = setTimeout(function(){ abort.abort(); }, TIMEOUT_MS);
		try{
			var response = await fetch(path, Object.assign({method: "POST", signal: abort.signal}, options));
			var text = await response.text();
			if (!response.ok) throw new Error(path + ": " + response.status + " " + text);
			return text;
		} finally {
			clearTimeout(timer);
		}
	}

	// ---- writing ----

	// Resolves to true if the write worked.
	async function write(tag, value, options){
		// The screen is only a drawing while it is being edited.
		if (window.HMI_EDIT) return false;
		var path = "/write/" + tag.split("/").map(encodeURIComponent).join("/");
		try{
			await post(path, Object.assign({body: new URLSearchParams({value: value})}, options));
			return true;
		} catch (error) {
			console.error(error);
			return false;
		}
	}

	async function write_from(element, tag, value){
		var ok = await write(tag, value);
		element.classList.toggle("hmi-error", !ok);
		return ok;
	}

	// Write an input or select's current value to its hmi-write tag.
	function submit(element){
		var tag = tag_of(element, "hmi-write");
		return tag ? write_from(element, tag, element.value) : Promise.resolve(false);
	}

	function press_value(element){ return element.getAttribute("hmi-press") || "1"; }
	function release_value(element){ return element.getAttribute("hmi-release") || "0"; }

	// ---- momentary buttons ----
	//
	// The important thing here is that a press is always followed by a release.  The release waits for
	// the press to finish so they can't arrive out of order, and is retried until it works.

	var held = new Map(); // element -> {pointer, tag, sent}
	var releasing = new Map(); // element -> the release still being sent

	function momentary_press(element, pointer){
		if (held.has(element)) return;
		var tag = tag_of(element, "hmi-momentary");
		if (!tag) return;
		// A previous release that hasn't gone through yet has to finish first.  Ignoring the press
		// is better than having it act at some later time when comms come back.
		if (releasing.has(element)) return;
		held.set(element, {pointer: pointer, tag: tag, sent: write_from(element, tag, press_value(element))});
	}

	async function momentary_release(element){
		var press = held.get(element);
		if (!press) return;
		held.delete(element);
		releasing.set(element, press);
		var pressed = await press.sent;
		var delay = 250;
		while (!await write_from(element, press.tag, release_value(element))){
			await sleep(delay);
			delay = Math.min(delay * 2, RETRY_MAX_MS);
		}
		releasing.delete(element);
		// The release working doesn't mean the press did.
		if (!pressed) element.classList.add("hmi-error");
	}

	function release_all(){
		Array.from(held.keys()).forEach(momentary_release);
	}

	function setup_momentary(){
		document.addEventListener("pointerdown", function(event){
			var element = event.target.closest("[hmi-momentary]");
			if (!element || element.disabled || event.button !== 0) return;
			// Capturing means we get the pointerup even if the pointer has moved off of the button.
			try{ element.setPointerCapture(event.pointerId); } catch (error) { console.error(error); }
			momentary_press(element, event.pointerId);
		});
		["pointerup", "pointercancel", "lostpointercapture"].forEach(function(name){
			document.addEventListener(name, function(event){
				held.forEach(function(press, element){
					if (press.pointer === event.pointerId) momentary_release(element);
				});
			});
		});
		// A long press on a touch screen would otherwise open a menu and cancel the press.
		document.addEventListener("contextmenu", function(event){
			if (event.target.closest("[hmi-momentary]")) event.preventDefault();
		});
		window.addEventListener("blur", release_all);
		document.addEventListener("visibilitychange", function(){
			if (document.hidden) release_all();
		});
		window.addEventListener("pagehide", function(){
			// The page is going away so there is no waiting or retrying.  keepalive lets the
			// request outlive the page.
			new Map([...held, ...releasing]).forEach(function(press, element){
				write(press.tag, release_value(element), {keepalive: true});
			});
			release_all();
		});
	}

	// ---- toggle buttons ----

	// PLC bools come back as true/false but get written as 1/0.
	function normalize(value){
		var text = String(value).toLowerCase();
		return text === "true" ? "1" : text === "false" ? "0" : text;
	}

	async function toggle(element){
		// With no good value there's no way to know which way to toggle.
		if (element._hmi_value === undefined || element._hmi_writing) return;
		var is_on = normalize(element._hmi_value) === normalize(press_value(element));
		var next = is_on ? release_value(element) : press_value(element);
		element._hmi_writing = true;
		if (await write_from(element, tag_of(element, "hmi-toggle"), next)){
			// The server only scans the PLC periodically, so the next few reads can still have the
			// old value.  Go with what was written until the reads catch up.
			element._hmi_expect = {value: next, until: Date.now() + 3000};
			set_toggle(element, next);
		}
		element._hmi_writing = false;
	}

	function set_toggle(element, value){
		var expect = element._hmi_expect;
		if (expect){
			if (normalize(value) !== normalize(expect.value) && Date.now() < expect.until) return;
			if (value !== expect.value) element._hmi_expect = null;
		}
		element._hmi_value = value;
		element.setAttribute("aria-pressed", normalize(value) === normalize(press_value(element)));
	}

	// ---- historian graphs ----

	function split(element, attr){
		return (element.getAttribute(attr) || "").split(",").map(function(s){ return s.trim(); }).filter(Boolean);
	}

	// Where to get historian graphs for this element, or null.  Browsers block http inside of https
	// pages, so those go through this server, which only knows the address on the body.
	window.hmi_historian_address = function(element){
		var parent = element.closest("[hmi-historian]");
		if (!parent) return null;
		var address = parent.getAttribute("hmi-historian").replace(/\/+$/, "");
		if (location.protocol === "https:" && address.startsWith("http:") && parent === document.body) return "/historian";
		return address;
	};

	function setup_trends(){
		document.querySelectorAll("iframe[hmi-trend]").forEach(function(element){
			var address = window.hmi_historian_address(element);
			if (address === null){
				console.error("no hmi-historian address for", element);
				return;
			}
			var query = new URLSearchParams();
			split(element, "hmi-trend").forEach(function(field){ query.append("field", field); });
			split(element, "hmi-pencolor").forEach(function(color){ query.append("color", color); });
			["hours", "min", "max", "average"].forEach(function(name){
				var value = element.getAttribute("hmi-" + name);
				if (value) query.set(name, value);
			});
			element.src = address + "/graph?" + query;
		});
	}

	// ---- reading ----

	function set_stale(element){
		element.classList.add("hmi-stale");
		element._hmi_value = undefined;
	}

	function set_select(element, text){
		element.value = text;
		if (element._hmi_class) element.classList.remove(...element._hmi_class);
		// If nothing matches the value the select goes blank, with no class.
		var option = element.options[element.selectedIndex];
		element._hmi_class = option ? Array.from(option.classList) : [];
		element.classList.add(...element._hmi_class);
	}

	function format(element, value){
		if (element.hasAttribute("hmi-format")){
			try{
				return sprintf(element.getAttribute("hmi-format"), value);
			} catch (error) {
				console.error(error);
			}
		}
		return String(value);
	}

	function update_element(element, tag, value){
		if (value === undefined || value === null){
			set_stale(element);
			return;
		}
		element.classList.remove("hmi-stale");

		var text = format(element, value);
		if (element.hasAttribute("hmi-toggle")){
			set_toggle(element, value);
		}
		if (element.hasAttribute("hmi-read")){
			if (element.matches("input,select,textarea")){
				// Don't overwrite something that is being edited.
				if (document.activeElement !== element){
					if (element.matches("select")) set_select(element, text);
					else element.value = text;
				}
			}else if (element.hasAttribute("data-value")){
				element.setAttribute("data-value", text);
			}else{
				element.textContent = text;
			}
		}
		element.dispatchEvent(new CustomEvent("hmi:update", {
			bubbles: true,
			detail: {tag: tag, value: value, text: text}
		}));
	}

	async function refresh(){
		var bound = [];
		document.querySelectorAll(READ_SELECTOR).forEach(function(element){
			var tag = read_tag_of(element);
			if (tag) bound.push({element: element, tag: tag});
		});
		if (bound.length === 0) return;

		var tags = Array.from(new Set(bound.map(function(b){ return b.tag; })));
		var values = {};
		try{
			values = JSON.parse(await post("/read_multi/", {
				headers: {"Content-Type": "application/json;charset=UTF-8"},
				body: JSON.stringify(tags)
			}));
		} catch (error) {
			// values is still empty, so everything gets marked stale.
			console.error(error);
		}
		bound.forEach(function(b){
			try{
				update_element(b.element, b.tag, values[b.tag]);
			} catch (error) {
				console.error(error);
			}
		});
	}

	async function poll(){
		while (true){
			await refresh();
			await sleep(POLL_MS);
		}
	}

	function start(){
		// Nothing is known until the first read comes back.
		document.querySelectorAll(READ_SELECTOR).forEach(set_stale);
		document.querySelectorAll("select[hmi-read]:not([hmi-write])").forEach(function(element){
			element.disabled = true;
		});

		setup_trends();
		setup_momentary();
		document.addEventListener("click", function(event){
			var element = event.target.closest("[hmi-toggle]");
			if (element) toggle(element);
		});
		document.addEventListener("keyup", function(event){
			if (event.key === "Enter" && event.target.matches("input[hmi-write]")) submit(event.target);
		});
		document.addEventListener("change", function(event){
			if (event.target.matches("select[hmi-write]")) submit(event.target);
		});
		poll();
	}

	return {start: start, write: write, submit: submit, tag_of: tag_of, prefix_of: prefix_of};
})();

function startup(){
	hmi.start();
}
