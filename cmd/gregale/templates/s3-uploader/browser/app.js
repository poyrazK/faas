import { uploadFile } from "./upload.js";

const form = document.querySelector("form");
const progress = document.querySelector("progress");
const status = document.querySelector("#status");

form.addEventListener("submit", async (event) => {
  event.preventDefault();
  const file = form.querySelector("#file").files[0];
  const token = form.querySelector("#token").value;
  const button = form.querySelector("button");
  button.disabled = true;
  progress.value = 0;
  try {
    const result = await uploadFile(file, {
      token,
      storage: localStorage,
      update(current, total, message) {
        progress.value = current / total;
        status.textContent = message;
      },
    });
    status.textContent = "Uploaded " + result.key + ".";
  } catch (err) {
    status.textContent = err.message + " Select the same file and try again to resume.";
  } finally {
    button.disabled = false;
  }
});
