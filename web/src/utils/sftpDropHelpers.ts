export interface UploadFileWithRelDir {
  file: File;
  relativeDir: string; // POSIX relative directory under target dir, e.g. "" or "subdir/nested"
}

interface WebkitFileSystemEntryLike {
  isFile: boolean;
  isDirectory: boolean;
  name: string;
}

interface WebkitFileEntryLike extends WebkitFileSystemEntryLike {
  file: (cb: (f: File) => void, errCb?: (err: unknown) => void) => void;
}

interface WebkitDirectoryReaderLike {
  readEntries: (
    cb: (entries: WebkitFileSystemEntryLike[]) => void,
    errCb?: (err: unknown) => void
  ) => void;
}

interface WebkitDirectoryEntryLike extends WebkitFileSystemEntryLike {
  createReader: () => WebkitDirectoryReaderLike;
}

function readAllDirectoryEntries(
  reader: WebkitDirectoryReaderLike
): Promise<WebkitFileSystemEntryLike[]> {
  return new Promise((resolve) => {
    const results: WebkitFileSystemEntryLike[] = [];
    const readBatch = () => {
      reader.readEntries(
        (batch) => {
          if (batch.length === 0) {
            resolve(results);
            return;
          }
          results.push(...batch);
          readBatch();
        },
        () => resolve(results)
      );
    };
    readBatch();
  });
}

async function traverseEntry(
  entry: WebkitFileSystemEntryLike,
  parentRelDir: string,
  out: UploadFileWithRelDir[]
): Promise<void> {
  if (entry.isFile) {
    const fileEntry = entry as WebkitFileEntryLike;
    const file = await new Promise<File | null>((resolve) => {
      fileEntry.file(
        (f) => resolve(f),
        () => resolve(null)
      );
    });
    if (file) {
      out.push({ file, relativeDir: parentRelDir });
    }
    return;
  }
  if (entry.isDirectory) {
    const dirEntry = entry as WebkitDirectoryEntryLike;
    const nextDir = parentRelDir ? `${parentRelDir}/${entry.name}` : entry.name;
    const children = await readAllDirectoryEntries(dirEntry.createReader());
    for (const child of children) {
      await traverseEntry(child, nextDir, out);
    }
  }
}

export async function extractDroppedFiles(
  dataTransfer: DataTransfer
): Promise<UploadFileWithRelDir[]> {
  const items = dataTransfer.items ? Array.from(dataTransfer.items) : [];
  const entries: WebkitFileSystemEntryLike[] = [];

  for (const item of items) {
    if (item.kind !== "file") continue;
    const getAsEntry = (
      item as DataTransferItem & {
        webkitGetAsEntry?: () => WebkitFileSystemEntryLike | null;
      }
    ).webkitGetAsEntry;
    if (typeof getAsEntry === "function") {
      const entry = getAsEntry.call(item);
      if (entry) {
        entries.push(entry);
      }
    }
  }

  if (entries.length > 0) {
    const out: UploadFileWithRelDir[] = [];
    for (const entry of entries) {
      await traverseEntry(entry, "", out);
    }
    return out;
  }

  return Array.from(dataTransfer.files).map((file) => ({
    file,
    relativeDir: "",
  }));
}

export function extractFolderInputFiles(
  fileList: FileList | File[]
): UploadFileWithRelDir[] {
  const files = Array.from(fileList);
  return files.map((file) => {
    const rel = (file as File & { webkitRelativePath?: string }).webkitRelativePath ?? "";
    if (!rel || !rel.includes("/")) {
      return { file, relativeDir: "" };
    }
    const parts = rel.split("/").filter(Boolean);
    parts.pop(); // remove filename
    return {
      file,
      relativeDir: parts.join("/"),
    };
  });
}
