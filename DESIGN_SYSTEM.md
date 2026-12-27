# ShareFUN 2.0 视觉与交互

主标为钴蓝底的折叠 S。小尺寸使用 web/public/sharefun.svg。页头与离线示例采用内嵌版本。修改时同步 web/src/components/BrandMark.tsx、web/scripts/preview.mjs 和触屏、ICO 资源。

全局变量见 web/src/theme.css。发送、收件、中转共享构图和交互位置。蓝色用于核心动作，中转下载侧采用绿色。任何涉及权限的区分同时保留文字、字母和图标。界面使用系统字体，深色模式和减少动态效果均可独立于品牌工作。

动效入口为 TransferStage 和 TransferSilk。真实传输从队列传入进度，离线 HTML 的进度仅作用户主动触发的演示。新页面应保持任务状态文字可读，不依赖画布表达唯一信息。管理界面优先批量操作和内容密度，访客端优先单手操作及清晰的主按钮。

## 欢迎页

使用 web/src/pages/WelcomePage.tsx 组织页面，字体由本机提供的 Manrope 可变字体和系统中日文字体组成。Manrope 授权随 web/public/fonts/LICENSE 分发。WelcomeHeroCanvas 驱动 welcome/weave.ts 中的贝塞尔纤维截面，前后字标层同步缩放。滚动只依据原生位置计算，首次展示不强制停留。优先使用浏览器自带的页面过渡，缺少支持时直接跳转。减少动态效果设置跳过动画，暂停按钮也能停止持续绘制。演示中的计数及文件只用于体验，与真实工作台使用的数据相互独立。
