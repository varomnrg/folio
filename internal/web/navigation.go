package web

// withNavigationScript leaves stored/exported bytes unchanged. The listener runs before artifact
// scripts and handles future links too, without rewriting hrefs or intercepting modified clicks.
func withNavigationScript(doc []byte) []byte {
	return injectScript(doc, []byte("<script>"+navigationScript+"</script>"))
}

const navigationScript = `(function(){document.addEventListener("click",function(e){
if(e.defaultPrevented||e.button!==0||e.ctrlKey||e.metaKey||e.shiftKey||e.altKey)return;
var a=e.target.closest&&e.target.closest("a[href]");
if(!a||a.hasAttribute("download"))return;
var href=a.getAttribute("href");if(!href||href.trim().charAt(0)==="#")return;
var u;try{u=new URL(a.href,document.baseURI)}catch(_){return}
if(u.protocol!=="http:"&&u.protocol!=="https:")return;
var here=new URL(location.href);
if(u.origin===here.origin&&u.pathname===here.pathname&&u.search===here.search)return;
if(u.origin===here.origin)return;
e.preventDefault();window.open(u.href,"_blank","noopener");
},true)})();`
