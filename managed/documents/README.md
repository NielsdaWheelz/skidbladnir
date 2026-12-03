# document text

the read-only mobile source preview follows the strict utf-8 and gb18030 decoding order from [t3’s shared file preview](https://github.com/pingdotgg/t3code/blob/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/packages/shared/src/filePreview.ts#L197).

skid bundles the document reader and terminal output formatter from [t3 v0.1.13](https://github.com/pingdotgg/t3code/tree/bc0f04da94f64b5e487c598761a43b4cf06b2ac9/apps/server/src/provider). the reader's shared-module import points to the local formatter. [t3 license](../src/skid_managed/LICENSE.t3)

the existing node build emits one private command, `skid-document-text.cjs`. a document attached to a question keeps its original file. successful extraction adds a plain-text path to the same answer. the signed host package carries both the reader and its dependencies. the [saxes source license](https://github.com/lddubeau/saxes/blob/211fa0ebec9b628affc09219199639887174bfc3/LICENSE) supplies the notice omitted from its npm tarball.
