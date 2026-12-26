// Add a copy button to each shell command. Without JavaScript or clipboard
// access, the page has no buttons.
if (navigator.clipboard) {
  for (const code of document.querySelectorAll(".console code, .language-console code")) {
    const pre = code.parentElement;
    const wrapper = document.createElement("div");
    const button = document.createElement("button");
    let timer;

    wrapper.className = "copyable";
    button.type = "button";
    button.textContent = "Copy";
    button.setAttribute("aria-live", "polite");

    button.addEventListener("click", async () => {
      try {
        // The first line is the command. The lines after it are its output.
        await navigator.clipboard.writeText(code.textContent.trim().split("\n")[0]);
        button.textContent = "Copied";
      } catch {
        button.textContent = "Failed";
      }

      clearTimeout(timer);
      timer = setTimeout(() => {
        button.textContent = "Copy";
      }, 2000);
    });

    pre.replaceWith(wrapper);
    wrapper.append(pre, button);
  }
}
