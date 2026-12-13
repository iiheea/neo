//go:build windows && amd64

package vulkan

import (
	"testing"
	"unsafe"
)

// These sizes/offsets are the Vulkan C ABI for a 64-bit Windows process.
// They are checked independently of the runtime driver to catch Go layout
// changes before a descriptor can be handed to native code.
func TestWindows64VulkanABI(t *testing.T) {
	for _, c := range []struct {
		Name             string
		Actual, Expected uintptr
	}{
		{"VkDescriptorSetLayoutBinding", unsafe.Sizeof(descriptorBinding{}), 24},
		{"VkDescriptorSetLayoutCreateInfo", unsafe.Sizeof(descriptorLayoutInfo{}), 32},
		{"VkDescriptorPoolCreateInfo", unsafe.Sizeof(descriptorPoolInfo{}), 40},
		{"VkDescriptorSetAllocateInfo", unsafe.Sizeof(descriptorAllocateInfo{}), 40},
		{"VkWriteDescriptorSet", unsafe.Sizeof(descriptorWrite{}), 64},
		{"VkVertexInputAttributeDescription", unsafe.Sizeof(vertexAttribute{}), 16},
		{"VkWin32SurfaceCreateInfoKHR", unsafe.Sizeof(win32SurfaceInfo{}), 40},
		{"VkSurfaceCapabilitiesKHR", unsafe.Sizeof(surfaceCapabilities{}), 52},
		{"VkSurfaceFormatKHR", unsafe.Sizeof(surfaceFormat{}), 8},
		{"VkApplicationInfo", unsafe.Sizeof(applicationInfo{}), 48},
		{"VkInstanceCreateInfo", unsafe.Sizeof(instanceInfo{}), 64},
		{"VkDeviceQueueCreateInfo", unsafe.Sizeof(queueInfo{}), 40},
		{"VkDeviceCreateInfo", unsafe.Sizeof(deviceInfo{}), 72},
		{"VkQueueFamilyProperties", unsafe.Sizeof(queueProperties{}), 24},
		{"VkPhysicalDeviceMemoryProperties", unsafe.Sizeof(memoryProperties{}), 520},
		{"VkMemoryRequirements", unsafe.Sizeof(memoryRequirements{}), 24},
		{"VkMemoryAllocateInfo", unsafe.Sizeof(allocateInfo{}), 32},
		{"VkImageCreateInfo", unsafe.Sizeof(imageInfo{}), 88},
		{"VkBufferCreateInfo", unsafe.Sizeof(bufferInfo{}), 56},
		{"VkSubmitInfo", unsafe.Sizeof(submitInfo{}), 72},
		{"VkImageMemoryBarrier", unsafe.Sizeof(imageBarrier{}), 72},
		{"VkBufferMemoryBarrier", unsafe.Sizeof(bufferBarrier{}), 56},
		{"VkBufferImageCopy", unsafe.Sizeof(imageCopy{}), 56},
		{"VkShaderModuleCreateInfo", unsafe.Sizeof(shaderModuleInfo{}), 40},
		{"VkPipelineShaderStageCreateInfo", unsafe.Sizeof(shaderStageInfo{}), 48},
		{"VkGraphicsPipelineCreateInfo", unsafe.Sizeof(graphicsPipelineInfo{}), 144},
		{"VkRenderPassCreateInfo", unsafe.Sizeof(renderPassInfo{}), 64},
		{"VkSubpassDescription", unsafe.Sizeof(subpassDescription{}), 72},
		{"VkImageViewCreateInfo", unsafe.Sizeof(imageViewInfo{}), 80},
		{"VkFramebufferCreateInfo", unsafe.Sizeof(framebufferInfo{}), 64},
		{"VkRenderPassBeginInfo", unsafe.Sizeof(renderPassBegin{}), 64},
		{"pNext offset", unsafe.Offsetof(header{}.Next), 8},
		{"device queue infos offset", unsafe.Offsetof(deviceInfo{}.Queues), 24},
		{"image extent offset", unsafe.Offsetof(imageInfo{}.Extent), 28},
		{"memory heaps offset", unsafe.Offsetof(memoryProperties{}.Heaps), 264},
		{"graphics layout offset", unsafe.Offsetof(graphicsPipelineInfo{}.Layout), 104},
	} {
		if c.Actual != c.Expected {
			t.Errorf("%s ABI: got %d want %d", c.Name, c.Actual, c.Expected)
		}
	}
}
func TestClosedVulkanDeviceRejectsRendering(t *testing.T) {
	d := &Device{}
	if _, err := d.ClearRGBA(1, 1, [4]float32{}); err == nil {
		t.Fatal("closed Vulkan device accepted rendering")
	}
	d.Close()
	d.Close()
}
