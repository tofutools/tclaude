"""What mkdocs does for the website (mkdocs.yml, `hooks`), beside turning Markdown into pages.

The Markdown stays as GitHub and the Steward show it. What the website makes more of is found in
the text itself:

- A task that is written down in two or three ways becomes tabs: a quote that begins with "You, to the Steward", a
  paragraph that begins with "In the dashboard:", and a fold called "With commands".
- A picture whose name is in docs/theme/docs/scenes.js becomes a scene in the house.
- A picture whose name is a folder in docs/assets/walks becomes a walk-through (docs/theme/docs/walk.js).
  A numbered list right before it goes into a fold, as it says the same.
- docs/index.md is for GitHub and the Steward only. On the website home.html stands in its place,
  and docs.html is the first page of the docs, at docs/.
- The addresses of styles and scripts end in a version (?v=…). A browser keeps a file for some
  minutes, and would otherwise show a new page with the styles of the one before.
- The search has every section of every page in the menu, and the commands in them.
"""

import hashlib
import json
import re
from html.parser import HTMLParser
from pathlib import Path
from xml.etree import ElementTree as etree

import yaml
from jinja2 import Template
from markdown import Extension
from markdown.treeprocessors import Treeprocessor
from mkdocs.exceptions import PluginError
from mkdocs.structure.files import File

THEME = Path(__file__).parent
FIRST_PAGE = "docs.md"

searched = {}  # the address of each page in the menu: (page, its HTML)


def on_config(config):
    searched.clear()
    config.markdown_extensions.append(WebsiteExtension())
    return config


practice = {}
tab_examples = {}


def checked_steps(steps, where):
    if not (isinstance(steps, list) and steps and all(
        isinstance(step, list) and len(step) == 3 and
        all(isinstance(part, str) and part.strip() for part in step) for step in steps
    )):
        raise PluginError(f"{where}: expected a list of [command, sample output, explanation]")


def on_files(files, config):
    practice.clear()
    tab_examples.clear()
    files.append(File.generated(config, FIRST_PAGE, content="# tclaude docs\n"))
    for path in sorted((THEME / "practice").glob("*.yml")):
        for title, demo in yaml.safe_load(path.read_text(encoding="utf-8")).items():
            checked_steps(demo["steps"], f"{path.name}: {title}")
            for name in demo["pages"]:
                if files.get_file_from_path(name) is None:
                    raise PluginError(f"{path.name}: {title}: missing page {name}")
                practice.setdefault(name, []).append((title, demo))
    for path in sorted((THEME / "examples").glob("*.yml")):
        for key, example in yaml.safe_load(path.read_text(encoding="utf-8")).items():
            name, _, section = key.partition("#")
            if not section or files.get_file_from_path(name) is None:
                raise PluginError(f"{path.name}: expected page.md#section, got {key}")
            if not example or example.keys() - {"steps", "reply"}:
                raise PluginError(f"{key}: supply steps or reply or both")
            if "steps" in example:
                checked_steps(example["steps"], key)
            if "reply" in example and not isinstance(example["reply"], str):
                raise PluginError(f"{key}: expected a sample Steward reply")
            by_section = tab_examples.setdefault(name, {})
            if section in by_section:
                raise PluginError(f"{key}: duplicate example")
            by_section[section] = example
    return files


def on_nav(nav, config, files):
    for item in nav.items:
        if item.is_section and item.title not in config.theme["sections"]:
            raise PluginError(f"mkdocs.yml: theme.sections has nothing about {item.title!r}")
    return nav


def on_page_markdown(markdown, page, config, files):
    if page.is_homepage:
        page.meta["template"] = "home.html"
    elif page.file.src_uri == FIRST_PAGE:
        page.meta["template"] = "docs.html"


terminal = Template((THEME / "terminal.html").read_text(encoding="utf-8"), autoescape=True)


def on_page_content(html, page, config, files):
    # The template has the title, and puts the list of sections between it and the text.
    title = re.match(r'\s*<h1(?: id="([^"]*)")?[^>]*>(.*?)</h1>', html, flags=re.S)
    if title:
        html = html[title.end():]
    page.meta["heading"] = plain(title[2]) if title else page.title
    page.meta["heading_id"] = title[1] if title else ""
    if page.ancestors:
        searched[page.url] = (page, html)
    # Keep search focused on the instructions, without indexing sample transcripts.
    name = page.file.src_uri
    if name in practice:
        html = terminal.render(examples=practice[name]) + html
    for section, example in tab_examples.get(name, {}).items():
        for key, way in (("steps", "type"), ("reply", "ask")):
            if key not in example:
                continue
            target = f"{section}-{way}"
            marker = f'<span data-example="{target}"></span>'
            if marker not in html:
                raise PluginError(f"{name}#{section}: missing {way} tab for {key}")
            html = html.replace(marker, terminal.render(**{key: example[key]}))
    return re.sub(r'<span data-example="[^"]+"></span>', '', html)


def door_pages(door):
    """The named tasks on a door. A bare path uses the title of the page."""
    for entry in door["pages"]:
        if isinstance(entry, str):
            entry = {"path": entry}
        path, _, anchor = entry["path"].partition("#")
        yield path, anchor, entry.get("label")


def on_env(env, config, files):
    def doc(path):
        """The address of a page of the docs. The build fails when it isn't there."""
        file = files.get_file_from_path(path)
        if file is None:
            raise PluginError(f"a template in docs/theme leads to docs/{path}, which is not there")
        return file.url

    def heading(path):
        """What a page calls itself. In the menu it can have a shorter name."""
        doc(path)
        return files.get_file_from_path(path).page.meta["heading"]

    env.globals.update(version=version(), doc=doc, heading=heading, door_pages=door_pages, sections_of=sections_of, first_page_of=first_page_of)
    return env


def sections_of(toc):
    """The sections of a page, without its title."""
    return [section for item in toc for section in (item.children if item.level == 1 else [item])]


def first_page_of(item):
    """The page that a section of the menu begins with."""
    return item if item.is_page else first_page_of(item.children[0])


def version():
    """One for all styles and scripts together, as they belong together."""
    files = sorted(path for path in THEME.rglob("*") if path.suffix in (".css", ".js"))
    return hashlib.sha256(b"".join(path.read_bytes() for path in files)).hexdigest()[:10]


def on_post_build(config):
    for folder in ("home", "docs", "house"):
        for script in Path(config.site_dir, folder).glob("*.js"):
            text = script.read_text(encoding="utf-8")
            text = re.sub(r"((?:from|import) ?\(?'\.{1,2}/[\w./-]+\.js)'", rf"\1?v={version()}'", text)
            script.write_text(text, encoding="utf-8")
    pages, sections, commands, numbers, anchors = [], [], {}, {}, {}
    for url, (page, html) in searched.items():
        number = numbers[page.file.src_uri] = len(pages)
        pages.append([page.meta["heading"], url, page.ancestors[-1].title])
        parts = Sections(page.meta["heading"], html).parts
        anchors[number] = {part["id"] for part in parts}
        for part in parts:
            sections.append([number, part["id"], part["title"], tidy(part["text"])])
            for command in commands_in(part["code"]):
                commands.setdefault(command, [number, part["id"], part["title"]])
    doors = {}
    for door in config.theme["doors"]:
        tasks = []
        for path, anchor, label in door_pages(door):
            if path not in numbers:
                raise PluginError(f"{door['name']}: docs/{path} must be in the menu to be searchable")
            number = numbers[path]
            if anchor not in anchors[number]:
                raise PluginError(f"{door['name']}: docs/{path}#{anchor} must point to a searchable heading")
            tasks.append([number, anchor, label or pages[number][0]])
        doors[door["name"].lower()] = tasks
    index = {
        "pages": pages,
        "sections": sections,
        "commands": [[text, *where] for text, where in commands.items()],
        "doors": doors,
    }
    Path(config.site_dir, "docs", "search.json").write_text(json.dumps(index, ensure_ascii=False, separators=(",", ":")), encoding="utf-8")


# ---- the search


def plain(html):
    return tidy(Sections("", html).parts[0]["text"])


def tidy(text):
    text = re.sub(r"\s+", " ", text).strip()
    return re.sub(r" ([.,;:!?)])(?=\s|$)", r"\1", text)


def commands_in(blocks):
    """The tclaude commands in blocks of code, without their comments."""
    for block in blocks:
        for line in re.sub(r"\\\n\s*", "", block).split("\n"):
            line = re.sub(r"\s+#\s.*$", "", line).strip()
            if line.startswith("tclaude ") and len(line) < 150:
                yield line


class Sections(HTMLParser):
    """Takes a page apart at its headings, into parts of {id, title, text, code}."""

    APART = {"p", "li", "td", "th", "tr", "div", "pre", "br", "button", "blockquote", "summary", "figcaption", "h4", "h5", "h6"}

    def __init__(self, title, html):
        super().__init__()
        self.parts = [{"id": "", "title": title, "text": "", "code": []}]
        self.in_heading = self.in_code = self.skips = False
        self.feed(html)
        self.close()
        for part in self.parts:
            part["title"] = tidy(part["title"])

    def handle_starttag(self, tag, attrs):
        attrs = dict(attrs)
        if tag in ("h2", "h3"):
            self.in_heading = True
            self.parts.append({"id": attrs.get("id", ""), "title": "", "text": "", "code": []})
        elif attrs.get("class") == "headerlink" or attrs.get("role") == "tab":
            self.skips = True
        elif tag == "pre":
            self.in_code = True
            self.parts[-1]["code"].append("")
        self.apart(tag)

    def handle_endtag(self, tag):
        if tag in ("h2", "h3"):
            self.in_heading = False
        elif tag in ("a", "button"):
            self.skips = False
        elif tag == "pre":
            self.in_code = False
        self.apart(tag)

    def apart(self, tag):
        if tag in self.APART:
            self.parts[-1]["text"] += " "

    def handle_data(self, data):
        if self.skips:
            return
        self.parts[-1]["title" if self.in_heading else "text"] += data
        if self.in_code:
            self.parts[-1]["code"][-1] += data


# ---- what the text becomes


class WebsiteExtension(Extension):
    def extendMarkdown(self, md):
        # After the headings have their ids (toc, 5), before the links are resolved (mkdocs, 0).
        md.treeprocessors.register(Website(md), "website", 4)


class Website(Treeprocessor):
    def run(self, root):
        three_ways(root)
        scenes = set(re.findall(r"^  '([\w-]+)':", (THEME / "docs/scenes.js").read_text(encoding="utf-8"), flags=re.M))
        for parent in list(root.iter()):
            for i, child in enumerate(list(parent)):
                if child.tag == "table":
                    parent[i] = scrolling(child)
                elif child.tag == "blockquote":
                    speech(child)
                elif child.tag == "p" and len(child) == 1 and child[0].tag == "img":
                    name = child[0].get("src", "").rsplit("/", 1)[-1].rsplit(".", 1)[0]
                    if name in scenes:
                        parent[i] = scene(child[0], name)
                    elif (THEME.parent / "assets/walks" / name).is_dir():
                        walk(parent, i, name)

        for pane in root.findall(".//div[@class='way click']"):
            if pane.find("figure[@data-walk]") is None:
                raise PluginError(
                    f"#{pane.get('id')}: Click it needs a walk-through. Put its image directly "
                    "after the numbered dashboard steps (see CONTRIBUTING.md)."
                )


def walk(parent, i, name):
    figure = etree.Element("figure", {"class": "walk", "data-walk": name})
    figure.append(parent[i])
    parent[i] = figure
    if i and parent[i - 1].tag == "ol":
        steps = parent[i - 1]
        parent.remove(steps)
        fold = etree.Element("details", {"class": "in-words"})
        etree.SubElement(fold, "summary").text = "The steps in words"
        fold.append(steps)
        parent.insert(i, fold)


def three_ways(root):
    """Puts the ways to do a task into one box, where the first of them stood. One way alone stays as it is."""
    sections = {}
    for element in root:
        if element.tag == "h2":
            here = sections.setdefault(element.get("id"), [])
        elif sections:
            here.append(element)
    for section, elements in sections.items():
        ways = {
            "click": first(elements, "p", "In the dashboard:"),
            "type": first(elements, "details", "With commands"),
            "ask": first(elements, "blockquote", "You, to the Steward"),
        }
        there = [element for element in elements if element in ways.values()]
        if len(there) < 2:
            continue
        box = etree.Element("div", {"class": "ways"})
        root.insert(list(root).index(there[0]), box)
        tabs = etree.SubElement(box, "div", {"class": "tabs", "role": "tablist", "aria-label": "Ways to do it"})
        for way, element in ways.items():
            if element is None:
                continue
            name = f"{section}-{way}"
            tab = etree.SubElement(tabs, "button", {"type": "button", "role": "tab", "id": f"{name}-tab", "aria-controls": name, "data-way": way})
            tab.text = "Ask your Steward" if way == "ask" else f"{way.capitalize()} it"
            pane = etree.SubElement(box, "div", {"class": f"way {way}", "role": "tabpanel", "id": name, "aria-labelledby": f"{name}-tab"})
            root.remove(element)
            element.tail = None
            if way == "type":
                etree.SubElement(pane, "span", {"data-example": name})
                element.remove(element.find("summary"))
                pane.extend(list(element))
                continue
            if way == "click":
                if not element.text:
                    raise PluginError(f"#{section}: write 'In the dashboard:' as plain words, not in bold")
                rest = element.text.lstrip().removeprefix("In the dashboard:").lstrip()
                element.text = rest[:1].upper() + rest[1:]
                if not text_of(element):  # the clicks are the list after it
                    after = elements[elements.index(element) + 1:][:1]
                    if not after or after[0].tag != "ol":
                        raise PluginError(f"#{section}: after 'In the dashboard:' alone comes a numbered list, with an empty line between them")
                    element = after[0]
                    root.remove(element)
                    element.tail = None
            pane.append(element)
            if way == "ask":
                etree.SubElement(pane, "span", {"data-example": name})
            if element.tag == "ol":  # and a picture of them
                after = elements[elements.index(element) + 1:][:1]
                if after and after[0].find("img") is not None and not text_of(after[0]):
                    root.remove(after[0])
                    pane.append(after[0])


def first(elements, tag, begins):
    """The first one with this tag whose words begin so."""
    return next((e for e in elements if e.tag == tag and text_of(e).startswith(begins)), None)


def text_of(element):
    return "".join(element.itertext()).strip()


def scrolling(table):
    """A wide table scrolls in itself, also with the keyboard."""
    box = etree.Element("div", {"class": "table", "tabindex": "0", "role": "region", "aria-label": "Table"})
    box.append(table)
    return box


def speech(quote):
    """What one says to an agent is a quote whose first words are "You, …" in bold. It becomes a message as in the chat."""
    who = quote.find("p/strong")
    if who is None or not text_of(who).startswith("You, "):
        return
    quote.set("class", "said")
    to = text_of(who).removeprefix("You, ").rstrip(":")
    said = who.tail or " "
    who.clear()
    who.tail = said
    who.tag = "span"
    who.set("class", "to")
    etree.SubElement(who, "b").text = "You"
    who[0].tail = f" {to}"
    for words in quote.iter("strong"):  # without the quotation marks, and with its @names
        parts = re.split(r"((?<!\w)@[\w-]+)", (words.text or "").removeprefix("“"))
        words.text = parts[0]
        for i in range(1, len(parts), 2):
            name = etree.Element("span", {"class": "name"})
            name.text, name.tail = parts[i], parts[i + 1]
            words.insert(i // 2, name)
        last = words[-1] if len(words) else None
        if last is None:
            words.text = words.text.removesuffix("”")
        else:
            last.tail = (last.tail or "").removesuffix("”")


def scene(image, name):
    figure = etree.Element("figure", {"class": "scene", "data-scene": name})
    figure.append(image)
    image.tail = None
    etree.SubElement(figure, "figcaption").text = image.get("alt", "").rstrip(".") + "."
    return figure
