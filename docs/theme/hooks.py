"""What mkdocs does for the home page (mkdocs.yml, `hooks`).

docs/index.md is what GitHub and the Steward show. On the website home.html stands in its place.
"""

from mkdocs.exceptions import PluginError


def on_page_markdown(markdown, page, config, files):
    if page.is_homepage:
        page.meta["template"] = "home.html"
        # A search would lead to words that the page there doesn't have.
        page.meta["search"] = {"exclude": True}


def on_env(env, config, files):
    def doc(path):
        """The address of a page of the docs. The build fails when it isn't there."""
        file = files.get_file_from_path(path)
        if file is None:
            raise PluginError(f"docs/theme/home.html leads to docs/{path}, which is not there")
        return file.url

    env.globals["doc"] = doc
    return env
