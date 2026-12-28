// Screen editor.  Runs on /edit/ pages, where every element has an hmi-src="file:position" attribute
// saying where it is in the source.  Changes are sent to the server, which makes them in the source
// file, and then the page is reloaded.
(function(){
	"use strict";

	var page = window.HMI_EDIT;
	var REMEMBER = "hmi-editor-" + page.screen;

	// ---- what can be edited ----

	// type: tag and trend get suggestions, anything else is a plain text box
	var FIELDS = {
		"hmi-read":        {label: "Shows tag", type: "tag"},
		"hmi-write":       {label: "Writes tag (empty = read only)", type: "tag"},
		"hmi-momentary":   {label: "Writes tag while held", type: "tag"},
		"hmi-toggle":      {label: "Toggles tag", type: "tag"},
		"hmi-graph":       {label: "Graphs tag (live only)", type: "tag"},
		"hmi-trend":       {label: "Historian fields (comma separated)", type: "trend"},
		"hmi-hours":       {label: "Hours to show"},
		"hmi-average":     {label: "Seconds to average over (empty = none)"},
		"hmi-secs":        {label: "Seconds to show"},
		"hmi-min":         {label: "Lowest value (empty = fit)"},
		"hmi-max":         {label: "Highest value (empty = fit)"},
		"hmi-pencolor":    {label: "Line color"},
		"hmi-update-rate": {label: "Drawing delay (ms)"},
		"hmi-format":      {label: "Format, like %.1f F"},
		"hmi-press":       {label: "Value when pressed / on (default 1)"},
		"hmi-release":     {label: "Value when released / off (default 0)"},
		"hmi-prefix":      {label: "Tag prefix for everything inside"},
		"class":           {label: "Class (look)"},
		"style":           {label: "Style, like width: 20%"}
	};

	var KINDS = [
		{name: "Historian graph", has: "hmi-trend", fields: ["hmi-trend", "hmi-hours", "hmi-min", "hmi-max", "hmi-average", "hmi-pencolor"]},
		{name: "Live graph", has: "hmi-graph", fields: ["hmi-graph", "hmi-secs", "hmi-min", "hmi-max", "hmi-pencolor"]},
		{name: "Momentary button", has: "hmi-momentary", fields: ["hmi-momentary", "hmi-press", "hmi-release"]},
		{name: "Toggle button", has: "hmi-toggle", fields: ["hmi-toggle", "hmi-press", "hmi-release"]},
		{name: "Indicator", has: "hmi-read", tag: "select", fields: ["hmi-read", "hmi-write"]},
		{name: "Input", has: "hmi-write", fields: ["hmi-read", "hmi-write", "hmi-format"]},
		{name: "Input", has: "hmi-read", tag: "input", fields: ["hmi-read", "hmi-write", "hmi-format"]},
		{name: "Value", has: "hmi-read", fields: ["hmi-read", "hmi-format"]}
	];

	var PALETTE = {
		"Value": '<div hmi-read="NewTag" hmi-format="%.1f"></div>',
		"Indicator": '<select hmi-read="NewTag">\n\t<option value="false">Off</option>\n\t<option value="true" class="ok">On</option>\n</select>',
		"Number input": '<input type="number" hmi-read="NewTag" hmi-write="NewTag">',
		"Momentary button": '<button hmi-momentary="NewTag">Button</button>',
		"Toggle button": '<button hmi-toggle="NewTag">Toggle</button>',
		"Historian graph": '<iframe hmi-trend="NewField" hmi-hours="12"></iframe>',
		"Label": '<span class="label">Label</span>',
		"Card": '<div class="flexvert card" style="width: 20%;">\n\t<div class="sectionheader">Title</div>\n</div>',
		"Row of cards": '<div class="sidebyside">\n</div>'
	};

	// ---- finding elements ----

	function place(element){
		var src = element.getAttribute("hmi-src");
		var colon = src.lastIndexOf(":");
		return {file: src.slice(0, colon), start: Number(src.slice(colon + 1))};
	}

	function elements_at(x, y){
		return document.elementsFromPoint(x, y).filter(function(e){ return e.hasAttribute("hmi-src"); });
	}

	function is_container(element){
		if (!element.matches("div,nav,section")) return false;
		if (element.matches("[hmi-read]")) return false;
		return element.children.length > 0 || element.matches(".card,.sidebyside,.flexvert");
	}

	function describe(element){
		var kind = KINDS.find(function(k){
			return element.hasAttribute(k.has) && (!k.tag || element.matches(k.tag));
		});
		if (kind) return kind.name;
		if (element.matches(".card")) return "Card";
		if (element.matches(".sidebyside")) return "Row";
		return "<" + element.tagName.toLowerCase() + ">";
	}

	// ---- the page ----

	function make(tag, props, children){
		var element = Object.assign(document.createElement(tag), props || {});
		(children || []).forEach(function(child){ element.append(child); });
		return element;
	}

	var overlay = make("div", {id: "hmi-editor-overlay"});
	var hover_box = make("div", {id: "hmi-editor-hover", className: "hmi-editor-box"});
	var selected_box = make("div", {id: "hmi-editor-selected", className: "hmi-editor-box"});
	var drop_box = make("div", {id: "hmi-editor-drop", className: "hmi-editor-box"});
	var panel = make("div", {id: "hmi-editor-panel"});
	document.body.append(overlay, hover_box, selected_box, drop_box, panel);

	var error_box = make("div", {className: "error"});
	var details = make("div");
	var where_select = make("select", {}, ["inside", "after", "before"].map(function(w){
		return make("option", {value: w, textContent: w});
	}));
	var add_note = make("span");

	function button(text, action, className){
		return make("button", {type: "button", textContent: text, onclick: action, className: className || ""});
	}

	panel.append(
		make("div", {}, [
			button("Undo", undo),
			make("a", {href: "/view/" + encodeURIComponent(page.screen), textContent: "Done editing"})
		]),
		error_box,
		details,
		make("h3", {textContent: "Add"}),
		make("p", {className: "note"}, [add_note]),
		make("div", {}, Object.keys(PALETTE).map(function(name){
			return button(name, function(){ add(PALETTE[name]); });
		}))
	);

	function show_box(box, element){
		if (!element){
			box.style.display = "none";
			return;
		}
		var r = element.getBoundingClientRect();
		set_box(box, r.left, r.top, r.width, r.height);
	}

	function set_box(box, left, top, width, height){
		Object.assign(box.style, {
			display: "block",
			left: left + window.scrollX + "px",
			top: top + window.scrollY + "px",
			width: width + "px",
			height: height + "px"
		});
	}

	function show_error(text){
		error_box.textContent = text || "";
		if (text) panel.scrollTop = 0;
	}

	// ---- talking to the server ----

	async function request(path, body){
		var response = await fetch(path, body && {
			method: "POST",
			headers: {"Content-Type": "application/json"},
			body: JSON.stringify(body)
		});
		if (!response.ok) throw new Error((await response.text()).trim());
		return response.json();
	}

	var busy = false;

	async function send(path, body){
		if (busy) return;
		busy = true;
		show_error("");
		try{
			var result = await request(path, body);
			reload(result.start >= 0 ? result : null);
		} catch (error) {
			show_error(error.message);
			busy = false;
		}
	}

	function change(action, file, more){
		return send("/editor/change", Object.assign({
			screen: page.screen,
			file: file,
			hash: page.hashes[file],
			action: action
		}, more));
	}

	function reload(select){
		sessionStorage.setItem(REMEMBER, JSON.stringify({
			select: select, x: window.scrollX, y: window.scrollY
		}));
		location.reload();
	}

	function undo(){
		if (!is_dirty_warned()) send("/editor/undo", {});
	}

	function add(source){
		if (is_dirty_warned()) return;
		if (selected){
			change("insert", selected.place.file, {target: selected.place.start, where: where_select.value, html: source});
		}else{
			change("insert", page.screen + ".html", {target: -1, html: source});
		}
	}

	// ---- selecting ----

	var selected = null; // {element, place, info, changes()}

	// True, with a message, if there are changes that would get lost.
	function is_dirty_warned(){
		if (!selected || !selected.changes || !selected.changes()) return false;
		show_error("Save or cancel the changes to this element first.");
		return true;
	}

	async function select(element){
		show_error("");
		selected = null;
		show_box(selected_box, element);
		details.replaceChildren();
		add_note.textContent = "Goes at the end of the screen. Pick something first to put it somewhere else.";
		if (!element){
			details.append(make("p", {className: "note", textContent:
				"Click something to edit it, or drag it to move it. Nothing on this page writes to the PLC."}));
			return;
		}
		var at = place(element);
		var current = selected = {element: element, place: at};
		var info;
		try{
			info = await request("/editor/element?" + new URLSearchParams({file: at.file, start: at.start}));
		} catch (error) {
			show_error(error.message);
			return;
		}
		if (selected !== current) return;
		if (info.hash !== page.hashes[at.file]){
			show_error(at.file + " was changed by something else. Reload the page before editing it.");
			return;
		}
		selected.info = info;
		where_select.value = is_container(element) ? "inside" : "after";
		add_note.replaceChildren("Goes ", where_select, " the selected " + describe(element) + ".");
		build_form();
	}

	function build_form(){
		var element = selected.element, info = selected.info, at = selected.place;
		var parents = [];
		for (var e = element.parentElement; e; e = e.parentElement){
			if (e.hasAttribute("hmi-src")) parents.unshift(e);
		}
		var path = make("p", {className: "path"});
		parents.forEach(function(parent){
			path.append(make("a", {textContent: describe(parent), onclick: function(){
				if (!is_dirty_warned()) select(parent);
			}}), " \u203a ");
		});
		path.append(make("b", {textContent: describe(element)}));
		details.append(path, make("p", {className: "note", textContent: at.file + ", line " + info.line}));

		var used_by = page.usedBy[at.file] || [];
		if (at.file !== page.screen + ".html"){
			details.append(make("p", {className: "note shared", textContent:
				"This is in " + at.file + ". Changing it affects every screen that uses it: " + used_by.join(", ")}));
		}

		var inputs = []; // {attr, input, before}
		var form = make("form");
		form.addEventListener("submit", function(event){
			event.preventDefault();
			save();
		});
		details.append(form);

		var text_input = null;
		var is_text = info.text !== null && !element.matches("[hmi-read],iframe,canvas") && !is_container(element);
		if (is_text){
			text_input = make("textarea", {rows: 2, value: info.text});
			form.append(make("label", {}, [make("span", {textContent: "Text"}), text_input]));
		}

		var kind = KINDS.find(function(k){ return k.has in info.attrs && (!k.tag || k.tag === info.tag); });
		var names = kind ? kind.fields.slice() : [];
		if (info.container && is_container(element)) names.push("hmi-prefix");
		names.push("class", "style");
		Object.keys(info.attrs).sort().forEach(function(name){
			if (!names.includes(name)) names.push(name);
		});
		names.forEach(function(name){
			var field = FIELDS[name] || {label: name};
			var before = info.attrs[name] || "";
			var input = make("input", {value: before, autocomplete: "off", spellcheck: false});
			input.disabled = info.locked.includes(name);
			var label = make("label", {}, [make("span", {textContent: field.label}), input]);
			if (field.type === "tag") tag_help(input, label, element);
			if (field.type === "trend") trend_help(input, label, element);
			form.append(label);
			inputs.push({attr: name, input: input, before: before});
		});

		var read_options = null;
		if (info.tag === "select"){
			if (info.options) read_options = options_form(form, info.options);
			else form.append(make("p", {className: "note", textContent: "Options can't be edited here: " + info.optionsError}));
		}
		var options_before = JSON.stringify(info.options);

		form.append(
			make("button", {type: "submit", textContent: "Save", className: "primary"}),
			button("Cancel", function(){ select(element); }),
			button("Duplicate", function(){
				if (!is_dirty_warned()) change("duplicate", at.file, {start: at.start});
			}),
			button("Delete", remove)
		);

		// What is different from the source, or null.
		selected.changes = function(){
			var changes = {}, attrs = {};
			inputs.forEach(function(i){
				if (i.input.value !== i.before) attrs[i.attr] = i.input.value === "" ? null : i.input.value;
			});
			if (Object.keys(attrs).length) changes.attrs = attrs;
			if (text_input && text_input.value !== info.text) changes.text = text_input.value;
			if (read_options && JSON.stringify(read_options()) !== options_before) changes.options = read_options();
			return Object.keys(changes).length ? changes : null;
		};
	}

	function save(){
		var changes = selected.changes();
		if (changes) change("update", selected.place.file, Object.assign({start: selected.place.start}, changes));
	}

	function remove(){
		if (selected && selected.info) change("delete", selected.place.file, {start: selected.place.start});
	}

	function options_form(form, options){
		var grid = make("div", {className: "options"});
		var rows = [];
		function row(option){
			var r = {
				value: make("input", {value: option.value}),
				text: make("input", {value: option.text}),
				class: make("input", {value: option.class})
			};
			r.class.setAttribute("list", "hmi-editor-classes");
			var remove_button = button("\u00d7", function(){
				rows.splice(rows.indexOf(r), 1);
				[r.value, r.text, r.class, remove_button].forEach(function(e){ e.remove(); });
			});
			rows.push(r);
			grid.append(r.value, r.text, r.class, remove_button);
		}
		["Value", "Text", "Class", ""].forEach(function(t){ grid.append(make("span", {textContent: t, className: "note"})); });
		options.forEach(row);
		form.append(
			make("h3", {textContent: "States"}),
			grid,
			datalist("hmi-editor-classes", ["ok", "warn", "fail"]),
			button("Add state", function(){ row({value: "", text: "", class: ""}); })
		);
		return function(){
			return rows.map(function(r){ return {value: r.value.value, text: r.text.value, class: r.class.value}; });
		};
	}

	function datalist(id, values){
		return make("datalist", {id: id}, values.map(function(v){ return make("option", {value: v}); }));
	}

	// ---- help for the tag boxes ----

	var help_count = 0;

	function tag_help(input, label, element){
		var parent = element.closest("[hmi-prefix]");
		var prefix = parent ? parent.getAttribute("hmi-prefix") : "";
		var id = "hmi-editor-list-" + help_count++;
		var note = make("span", {className: "note"});
		label.append(datalist(id, page.tags.map(function(tag){
			return prefix && tag.startsWith(prefix) ? tag.slice(prefix.length) : tag;
		})), note);
		input.setAttribute("list", id);

		// Show what the tag reads right now so that typos are easy to see.
		var timer = null;
		async function check(){
			var tag = input.value;
			if (!tag){
				note.textContent = "";
				return;
			}
			if (!tag.includes("/")) tag = prefix + tag;
			var value;
			try{
				value = (await request("/read_multi/", [tag]))[tag];
			} catch (error) {
				value = null;
			}
			note.textContent = tag + (value === null || value === undefined ? " can't be read" : " = " + value);
		}
		input.addEventListener("input", function(){
			clearTimeout(timer);
			timer = setTimeout(check, 700);
		});
		check();
	}

	async function trend_help(input, label, element){
		var parent = element.closest("[hmi-historian]");
		if (!parent) return;
		var note = make("span", {className: "note"});
		label.append(note);
		try{
			var result = await request(parent.getAttribute("hmi-historian").replace(/\/+$/, "") + "/api/fields");
			var id = "hmi-editor-list-" + help_count++;
			label.append(datalist(id, result.fields.map(function(f){ return f.name; })));
			input.setAttribute("list", id);
			note.textContent = "The historian keeps " + result.history_hours + " hours.";
		} catch (error) {
			note.textContent = "Can't get the field list from the historian.";
		}
	}

	// ---- mouse and keyboard ----

	var press = null; // {x, y, element, dragging, drop}

	overlay.addEventListener("pointerdown", function(event){
		if (event.button !== 0) return;
		overlay.setPointerCapture(event.pointerId);
		var hits = elements_at(event.clientX, event.clientY);
		// Dragging from inside of what is selected moves that, which is how to get a hold of a whole card.
		var grabbed = selected && hits.includes(selected.element) ? selected.element : hits[0];
		press = {x: event.clientX, y: event.clientY, hit: hits[0] || null, element: grabbed || null, dragging: false, drop: null};
	});

	overlay.addEventListener("pointermove", function(event){
		if (!press){
			show_box(hover_box, elements_at(event.clientX, event.clientY)[0]);
			return;
		}
		if (!press.element) return;
		if (!press.dragging){
			if (Math.hypot(event.clientX - press.x, event.clientY - press.y) < 6) return;
			if (is_dirty_warned()){
				press = null;
				return;
			}
			press.dragging = true;
			show_box(hover_box, press.element);
		}
		press.drop = find_drop(press.element, event.clientX, event.clientY);
		show_drop(press.drop);
	});

	overlay.addEventListener("pointerup", function(){
		var done = press;
		press = null;
		show_drop(null);
		if (!done) return;
		if (!done.dragging){
			if (!is_dirty_warned()) select(done.hit);
		}else if (done.drop){
			var from = place(done.element);
			change("move", from.file, {start: from.start, target: place(done.drop.element).start, where: done.drop.where});
		}
	});

	overlay.addEventListener("pointercancel", function(){
		press = null;
		show_drop(null);
	});
	overlay.addEventListener("pointerleave", function(){ show_box(hover_box, null); });

	function is_sideways(element){
		var style = getComputedStyle(element.parentElement);
		return style.display === "flex" && style.flexDirection.startsWith("row");
	}

	// Only places in the same source file will do.
	function find_drop(dragged, x, y){
		var file = place(dragged).file;
		var target = elements_at(x, y).find(function(e){
			return !dragged.contains(e) && place(e).file === file;
		});
		if (!target) return null;
		var r = target.getBoundingClientRect();
		var sideways = is_sideways(target);
		var from_start = sideways ? x - r.left : y - r.top;
		var size = sideways ? r.width : r.height;
		if (is_container(target) && from_start > 10 && size - from_start > 10){
			return {element: target, where: "inside"};
		}
		return {element: target, where: from_start < size / 2 ? "before" : "after", sideways: sideways};
	}

	function show_drop(drop){
		if (!drop){
			show_box(drop_box, null);
			return;
		}
		drop_box.classList.toggle("inside", drop.where === "inside");
		if (drop.where === "inside"){
			show_box(drop_box, drop.element);
			return;
		}
		var r = drop.element.getBoundingClientRect();
		var before = drop.where === "before";
		if (drop.sideways) set_box(drop_box, (before ? r.left : r.right) - 2, r.top, 4, r.height);
		else set_box(drop_box, r.left, (before ? r.top : r.bottom) - 2, r.width, 4);
	}

	window.addEventListener("keydown", function(event){
		if (panel.contains(event.target)) return;
		if (event.key === "Escape"){
			if (press){
				press = null;
				show_drop(null);
			}else if (!is_dirty_warned()) select(null);
		}
		else if (event.key === "Delete") remove();
		else if (event.key === "z" && (event.ctrlKey || event.metaKey)) undo();
		else return;
		event.preventDefault();
	});

	window.addEventListener("beforeunload", function(event){
		if (!busy && selected && selected.changes && selected.changes()) event.preventDefault();
	});

	// Elements move around as values come in.
	setInterval(function(){
		if (selected && !press) show_box(selected_box, selected.element);
	}, 500);
	window.addEventListener("resize", function(){ show_box(selected_box, selected && selected.element); });

	// ---- start, going back to how things were before a reload ----

	var remembered = JSON.parse(sessionStorage.getItem(REMEMBER) || "null");
	sessionStorage.removeItem(REMEMBER);
	var again = null;
	if (remembered){
		if (remembered.select){
			again = document.querySelector('[hmi-src="' + remembered.select.file + ":" + remembered.select.start + '"]');
		}
		window.addEventListener("load", function(){ window.scrollTo(remembered.x, remembered.y); });
	}
	select(again);
})();
