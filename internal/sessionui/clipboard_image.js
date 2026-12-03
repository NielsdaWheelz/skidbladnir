// Read embedded image representations only. File URLs and HTML stay on the pasteboard.
ObjC.import("AppKit")

function run(args) {
    const board = $.NSPasteboard.generalPasteboard
    const changed = board.changeCount
    const items = board.pasteboardItems
    const formats = [
        ["public.png", "png"], ["public.jpeg", "jpg"], ["com.compuserve.gif", "gif"],
        ["org.webmproject.webp", "webp"], ["com.microsoft.bmp", "bmp"], ["com.microsoft.ico", "ico"],
    ]
    let count = 0, total = 0
    for (let i = 0; i < items.count; i++) {
        const item = items.objectAtIndex(i)
        let data, ext
        for (const [type, suffix] of formats) {
            data = item.dataForType(type)
            if (data && data.length) { ext = suffix; break }
        }
        if (!ext) {
            const tiff = item.dataForType("public.tiff")
            if (!tiff || !tiff.length) continue
            data = $.NSBitmapImageRep.imageRepWithData(tiff).representationUsingTypeProperties($.NSBitmapImageFileTypePNG, $({}))
            if (!data || !data.length) throw Error("could not read the clipboard image")
            ext = "png"
        }
        total += data.length
        if (++count > Number(args[1]) || data.length > Number(args[2]) || total > Number(args[3])) return "oversize"
        const path = args[0] + "/" + String(count).padStart(3, "0") + "." + ext
        if (!data.writeToFileAtomically(path, true)) throw Error("could not preserve the clipboard image")
    }
    if (board.changeCount !== changed) return "changed"
    return count === 0 ? "empty" : "ready"
}
